//go:build integration

package csvjobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/6kCraze/cloudforge/internal/csvjobs"
	"github.com/6kCraze/cloudforge/internal/database"
	"github.com/6kCraze/cloudforge/internal/httpapi"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/6kCraze/cloudforge/internal/testenv"
	"log/slog"
)

func TestCSVDurableJobHTTPAndFencing(t *testing.T) {
	cfg, err := testenv.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var version int
	if err := pool.QueryRow(ctx, `SELECT max(version_id) FROM public.goose_db_version WHERE is_applied`).Scan(&version); err != nil || version < 11 {
		t.Fatalf("isolated test schema must be at 11: %d %v", version, err)
	}
	store, err := csvjobs.Open(t.TempDir(), pool)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	jobStore := jobs.NewStore(pool)
	api := httpapi.New(jobs.NewService(jobStore), pool, slog.New(slog.NewTextHandler(io.Discard, nil))).WithCSV(store).Handler()
	key := "csv-integration-" + time.Now().Format("20060102150405.000000000")
	data := "id,name\n1,Ada\n2,\n3,Lin\n"
	post := func(body string, required string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/csv-jobs", strings.NewReader(body))
		req.Header.Set("Content-Type", "text/csv")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("X-Required-Columns", required)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	created := post(data, "name")
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var response struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM cloudforge.csv_inputs WHERE job_id=$1`, response.ID)
		_, _ = pool.Exec(c, `DELETE FROM cloudforge.job_attempts WHERE job_id=$1`, response.ID)
		_, _ = pool.Exec(c, `DELETE FROM cloudforge.outbox_events WHERE aggregate_id=$1`, response.ID)
		_, _ = pool.Exec(c, `DELETE FROM cloudforge.jobs WHERE id=$1`, response.ID)
	})
	if response.Status != jobs.StatusQueued {
		t.Fatalf("initial state %s", response.Status)
	}
	if rec := post(strings.Repeat("x", csvjobs.MaxInputBytes+1), "name"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize upload: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(data, "name"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), response.ID) {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("id,name\n9,Other\n", "name"); rec.Code != http.StatusConflict {
		t.Fatalf("conflict: %d %s", rec.Code, rec.Body.String())
	}
	var intentCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM cloudforge.outbox_events WHERE aggregate_id=$1 AND event_type='job.ready'`, response.ID).Scan(&intentCount); err != nil || intentCount != 1 {
		t.Fatalf("intent count %d: %v", intentCount, err)
	}
	claimed, err := jobStore.ClaimByID(ctx, response.ID, "csv-test-worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobStore.ClaimByID(ctx, response.ID, "other-worker"); !errors.Is(err, jobs.ErrNotClaimable) {
		t.Fatalf("duplicate claim: %v", err)
	}
	before := httptest.NewRecorder()
	api.ServeHTTP(before, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+response.ID+"/csv/normalized", nil))
	if before.Code != http.StatusConflict {
		t.Fatalf("early download: %d", before.Code)
	}
	result, err := store.Execute(ctx, claimed)
	if err != nil {
		t.Fatal(err)
	}
	var invalid map[string]any
	if err := json.Unmarshal(result, &invalid); err != nil {
		t.Fatal(err)
	}
	invalid["output_id"] = "00000000-0000-0000-0000-000000000000"
	badResult, _ := json.Marshal(invalid)
	if err := jobStore.MarkSucceeded(ctx, response.ID, "csv-test-worker", *claimed.AttemptID, badResult); err == nil {
		t.Fatal("database accepted result for another job")
	}
	if err := jobStore.MarkSucceeded(ctx, response.ID, "csv-test-worker", *claimed.AttemptID, result); err != nil {
		t.Fatal(err)
	}
	if err := jobStore.MarkSucceeded(ctx, response.ID, "other-worker", *claimed.AttemptID, result); !errors.Is(err, jobs.ErrOwnershipLost) {
		t.Fatalf("stale terminal write: %v", err)
	}
	history := httptest.NewRecorder()
	api.ServeHTTP(history, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+response.ID+"/attempts", nil))
	var attempts struct {
		Attempts []jobs.Attempt `json:"attempts"`
	}
	if history.Code != http.StatusOK || json.Unmarshal(history.Body.Bytes(), &attempts) != nil || len(attempts.Attempts) != 1 || attempts.Attempts[0].Outcome != "succeeded" {
		t.Fatalf("attempt history: %d %s", history.Code, history.Body.String())
	}
	for kind, want := range map[string]string{"normalized": "id,name\n1,Ada\n3,Lin\n", "errors": "record,code\n3,required_empty\n"} {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/jobs/"+response.ID+"/csv/"+kind, nil))
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("%s download: %d %q", kind, rec.Code, rec.Body.String())
		}
	}
}
