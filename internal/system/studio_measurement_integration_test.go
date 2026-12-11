//go:build integration

package system_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/6kCraze/cloudforge/internal/benchmark"
	"github.com/6kCraze/cloudforge/internal/httpapi"
	"github.com/6kCraze/cloudforge/internal/images"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

type measuredStudioJob struct {
	ID           string  `json:"id"`
	Fixture      string  `json:"fixture"`
	InputSHA256  string  `json:"input_sha256"`
	OutputSHA256 string  `json:"output_sha256"`
	Worker       string  `json:"worker"`
	Status       string  `json:"status"`
	AttemptCount int16   `json:"attempt_count"`
	PreclaimMS   float64 `json:"preclaim_ms"`
	LatencyMS    float64 `json:"latency_ms"`
}

type studioMeasurement struct {
	Profile        string              `json:"profile"`
	EngineCommit   string              `json:"engine_commit"`
	SourceDirty    bool                `json:"source_dirty"`
	GoVersion      string              `json:"go_version"`
	PostgreSQL     string              `json:"postgresql_version"`
	OS             string              `json:"os"`
	Architecture   string              `json:"architecture"`
	FixtureSHA256  []string            `json:"fixture_sha256"`
	Workers        int                 `json:"workers"`
	Images         int                 `json:"images"`
	ElapsedMS      float64             `json:"elapsed_ms"`
	Throughput     float64             `json:"successful_jobs_per_second"`
	Succeeded      int                 `json:"succeeded"`
	Failed         int                 `json:"failed"`
	Retried        int                 `json:"retried_jobs"`
	Jobs           []measuredStudioJob `json:"jobs"`
	TimingBoundary string              `json:"timing_boundary"`
	ResourceScope  string              `json:"resource_scope"`
}

// This opt-in measurement runs the real HTTP handlers, PostgreSQL, dispatcher,
// RabbitMQ consumers and image processor. They share the go-test process; its
// numbers are not comparable to the separate-process v0.6.0 benchmark.
func TestStudioMeasuredNativeBatch(t *testing.T) {
	if os.Getenv("CLOUDFORGE_STUDIO_BENCHMARK") != "1" {
		t.Skip("opt-in Studio measurement")
	}
	workers, err := strconv.Atoi(os.Getenv("CLOUDFORGE_BENCH_WORKERS"))
	if err != nil || (workers != 1 && workers != 2) {
		t.Fatal("one or two workers required")
	}
	count, err := strconv.Atoi(os.Getenv("CLOUDFORGE_BENCH_IMAGES"))
	if err != nil || (count != 10 && count != 25) {
		t.Fatal("10 or 25 images required")
	}
	resultPath := os.Getenv("CLOUDFORGE_BENCH_RESULT")
	if !filepath.IsAbs(resultPath) {
		t.Fatal("absolute result path required")
	}
	f := newProcessingFixture(t)
	var version int
	if err := f.pool.QueryRow(context.Background(), `SELECT max(version_id) FROM public.goose_db_version WHERE is_applied`).Scan(&version); err != nil || version < 11 {
		t.Fatalf("test schema must be at 11: %d %v", version, err)
	}
	root := t.TempDir()
	storage, err := images.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	server := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, storage).Handler())
	t.Cleanup(server.Close)
	fixtureDir := filepath.Join(t.TempDir(), "fixtures")
	fixtures, err := benchmark.GenerateFixtures(fixtureDir, count)
	if err != nil {
		t.Fatal(err)
	}
	manifest := jobs.ProcessingManifest{Operation: jobs.TypeImageThumbnail}
	for _, fixture := range fixtures {
		manifest.Items = append(manifest.Items, jobs.ProcessingItemSpec{ID: uuid.NewString(), Name: fixture.Name})
	}
	for i := 0; i < workers; i++ {
		worker := f.startWorker(t, fmt.Sprintf("studio-measured-%d", i+1), f.jobs, storage.Execute, func() {})
		t.Cleanup(func() { stopWorker(t, worker) })
	}
	f.waitForConsumers(t, workers)
	startV4Dispatcher(t, f.v3Fixture)
	started := time.Now()
	batch, _ := f.create(t, server, manifest)
	for i, fixture := range fixtures {
		content, err := os.ReadFile(filepath.Join(fixtureDir, fixture.Name))
		if err != nil {
			t.Fatal(err)
		}
		processingRequest(t, server, http.MethodPut, contentPath(batch.ID, manifest.Items[i].ID), "", content, http.StatusAccepted)
	}
	processingRequest(t, server, http.MethodPost, "/v1/processing-batches/"+batch.ID+"/seal", "", nil, http.StatusOK)
	deadline := time.After(60 * time.Second)
	var page jobs.ProcessingItemsPage
	for {
		data := processingRequest(t, server, http.MethodGet, "/v1/processing-batches/"+batch.ID+"/items?limit=25", "", nil, http.StatusOK)
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		terminal := len(page.Items) == count
		for _, item := range page.Items {
			if item.JobStatus == nil || (*item.JobStatus != jobs.StatusSucceeded && *item.JobStatus != jobs.StatusFailed) {
				terminal = false
			}
		}
		if terminal {
			break
		}
		select {
		case <-deadline:
			t.Fatal("Studio measurement timed out")
		case <-time.After(50 * time.Millisecond):
		}
	}
	elapsed := float64(time.Since(started)) / float64(time.Millisecond)
	f.waitForACKs(t, count)
	m := studioMeasurement{Profile: "studio-native-thumbnail-inprocess", Workers: workers, Images: count, ElapsedMS: elapsed, TimingBoundary: "monotonic before manifest POST through first all-terminal items response; includes sequential uploads, seal and polling", ResourceScope: "API, dispatcher and workers share go-test process; per-process CPU and memory unavailable"}
	m.GoVersion, m.OS, m.Architecture = runtime.Version(), runtime.GOOS, runtime.GOARCH
	if out, e := exec.Command("git", "rev-parse", "HEAD").Output(); e == nil {
		m.EngineCommit = strings.TrimSpace(string(out))
	}
	if out, e := exec.Command("git", "status", "--porcelain=v1").Output(); e == nil {
		m.SourceDirty = len(out) > 0
	}
	if e := f.pool.QueryRow(context.Background(), `SELECT version()`).Scan(&m.PostgreSQL); e != nil {
		t.Fatal(e)
	}
	for i, item := range page.Items {
		if item.Name != fixtures[i].Name {
			t.Fatalf("fixture mapping changed: %q != %q", item.Name, fixtures[i].Name)
		}
		if item.JobID == nil {
			t.Fatal("missing job mapping")
		}
		job, err := f.jobs.Get(context.Background(), *item.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.StartedAt == nil || job.CompletedAt == nil || job.ClaimedBy == nil {
			t.Fatalf("missing persisted timing or owner: %s", job.ID)
		}
		if job.AttemptCount > 1 {
			m.Retried++
		}
		if job.Status == jobs.StatusFailed {
			m.Failed++
			t.Fatalf("measured job failed: %s", job.ID)
		}
		m.Succeeded++
		fixture := fixtures[i]
		persistedItem := f.item(t, batch.ID, item.ID)
		stored, readInputErr := os.ReadFile(filepath.Join(root, "inputs", persistedItem.InputID, "image"))
		if readInputErr != nil || fmt.Sprintf("%x", sha256.Sum256(stored)) != fixture.SHA256 {
			t.Fatalf("stored input hash mismatch: %s %v", job.ID, readInputErr)
		}
		m.FixtureSHA256 = append(m.FixtureSHA256, fixture.SHA256)
		res, err := server.Client().Get(server.URL + "/v1/jobs/" + job.ID + "/thumbnail")
		if err != nil {
			t.Fatal(err)
		}
		output, readErr := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		_ = res.Body.Close()
		if readErr != nil || res.StatusCode != 200 {
			t.Fatalf("output download failed: %s %d %v", job.ID, res.StatusCode, readErr)
		}
		img, format, err := image.Decode(bytes.NewReader(output))
		if err != nil || format != "png" || img.Bounds().Dx() > 320 || img.Bounds().Dy() > 320 {
			t.Fatalf("invalid output %s: %v", job.ID, err)
		}
		h := sha256.Sum256(output)
		m.Jobs = append(m.Jobs, measuredStudioJob{ID: job.ID, Fixture: fixture.Name, InputSHA256: fixture.SHA256, OutputSHA256: hex.EncodeToString(h[:]), Worker: *job.ClaimedBy, Status: job.Status, AttemptCount: job.AttemptCount, PreclaimMS: float64(job.StartedAt.Sub(job.CreatedAt)) / float64(time.Millisecond), LatencyMS: float64(job.CompletedAt.Sub(job.CreatedAt)) / float64(time.Millisecond)})
	}
	m.Throughput = float64(m.Succeeded) / (elapsed / 1000)
	if err := os.MkdirAll(filepath.Dir(resultPath), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(resultPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(file).Encode(m); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("Studio measurement: %d/%d succeeded, %.3f jobs/s, %.1f ms", m.Succeeded, count, m.Throughput, m.ElapsedMS)
}
