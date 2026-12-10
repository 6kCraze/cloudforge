//go:build integration

package system_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/6kCraze/cloudforge/internal/csvjobs"
	"github.com/6kCraze/cloudforge/internal/httpapi"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func TestCSVWorkflowAcrossOutboxBrokerAndWorker(t *testing.T) {
	f := newProcessingFixture(t)
	var version int
	if err := f.pool.QueryRow(context.Background(), `SELECT max(version_id) FROM public.goose_db_version WHERE is_applied`).Scan(&version); err != nil || version < 11 {
		t.Fatalf("isolated test schema must be at 11: %d %v", version, err)
	}
	store, err := csvjobs.Open(t.TempDir(), f.pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := httptest.NewServer(httpapi.New(jobs.NewService(f.jobs), f.pool, f.logger).WithCSV(store).Handler())
	t.Cleanup(server.Close)
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/v1/csv-jobs", strings.NewReader("id,name\n1,Ada\n2,\n"))
	req.Header.Set("Content-Type", "text/csv")
	req.Header.Set("Idempotency-Key", uuid.NewString())
	req.Header.Set("X-Required-Columns", "name")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	err = json.NewDecoder(resp.Body).Decode(&accepted)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("CSV intake status=%d: %v", resp.StatusCode, err)
	}
	f.extraJobs = append(f.extraJobs, accepted.ID)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM cloudforge.csv_inputs WHERE job_id=$1`, accepted.ID)
	})
	w := f.startWorker(t, "csv-distributed-worker", f.jobs, store.Execute, func() {})
	f.waitForConsumers(t, 1)
	startV4Dispatcher(t, f.v3Fixture)
	completed := f.waitForStatus(t, accepted.ID, jobs.StatusSucceeded)
	f.waitForACKs(t, 1)
	stopWorker(t, w)
	f.waitForReady(t, 0)
	if completed.AttemptCount != 1 || completed.ClaimedBy == nil || *completed.ClaimedBy != "csv-distributed-worker" {
		t.Fatalf("job ownership %+v", completed)
	}
	for kind, want := range map[string]string{"normalized": "id,name\n1,Ada\n", "errors": "record,code\n3,required_empty\n"} {
		res, err := server.Client().Get(server.URL + "/v1/jobs/" + accepted.ID + "/csv/" + kind)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if readErr != nil || res.StatusCode != 200 || string(body) != want {
			t.Fatalf("%s output status=%d body=%q err=%v", kind, res.StatusCode, body, readErr)
		}
	}
}
