//go:build integration

package system_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/6kCraze/cloudforge/internal/dispatcher"
	"github.com/6kCraze/cloudforge/internal/httpapi"
	"github.com/6kCraze/cloudforge/internal/images"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/jackc/pgx/v5/pgconn"
)

func operationFixtureServer(t *testing.T, f *processingFixture) (*images.Store, *httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	storage, err := images.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	server := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, storage).Handler())
	t.Cleanup(server.Close)
	return storage, server, root
}
func createOperationItem(t *testing.T, f *processingFixture, server *httptest.Server, kind, options string, data []byte) (jobs.ProcessingBatch, jobs.ProcessingItem) {
	t.Helper()
	m := newManifest(1)
	m.Operation = kind
	m.Options = json.RawMessage(options)
	batch, _ := f.create(t, server, m)
	processingRequest(t, server, "PUT", contentPath(batch.ID, m.Items[0].ID), "", data, 202)
	item := f.item(t, batch.ID, m.Items[0].ID)
	if f.intentCount(t, item.InputID) != 1 {
		t.Fatal("missing operation intent")
	}
	job := f.getJob(t, *item.JobID)
	if job.Type != kind {
		t.Fatalf("operation %s != %s", job.Type, kind)
	}
	var payload jobs.ImagePayload
	if json.Unmarshal(job.Payload, &payload) != nil {
		t.Fatal("payload")
	}
	canonical, err := jobs.NormalizeImageOptions(kind, json.RawMessage(options))
	if err != nil {
		t.Fatal(err)
	}
	var left, right any
	_ = json.Unmarshal(payload.Options, &left)
	_ = json.Unmarshal(canonical, &right)
	l, _ := json.Marshal(left)
	r, _ := json.Marshal(right)
	if !bytes.Equal(l, r) {
		t.Fatal("accepted options changed")
	}
	processingRequest(t, server, "PUT", contentPath(batch.ID, item.ID), "", data, 200)
	if f.intentCount(t, item.InputID) != 1 {
		t.Fatal("duplicate operation job")
	}
	return batch, item
}
func assertOperationDownload(t *testing.T, server *httptest.Server, job jobs.Job, format string, width, height int) jobs.ImageResult {
	t.Helper()
	var result jobs.ImageResult
	if json.Unmarshal(job.Result, &result) != nil || jobs.ValidateImageResult(job, result) != nil {
		t.Fatal("stored result", string(job.Result))
	}
	response, err := server.Client().Get(server.URL + "/v1/jobs/" + job.ID + "/output")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, actual, err := image.Decode(bytes.NewReader(data))
	ext := "png"
	mime := "image/png"
	if format == "jpeg" {
		ext = "jpg"
		mime = "image/jpeg"
	}
	if err != nil || response.StatusCode != 200 || actual != format || decoded.Bounds().Dx() != width || decoded.Bounds().Dy() != height || int64(len(data)) != result.Bytes {
		t.Fatalf("download status=%d format=%s expected=%s metadata=%+v err=%v", response.StatusCode, actual, format, result, err)
	}
	if response.Header.Get("Content-Type") != mime || response.Header.Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="output-%s.%s"`, job.ID, ext) {
		t.Fatal("download headers", response.Header)
	}
	return result
}

func TestProcessingStudio2BResizeWorkflow(t *testing.T) {
	f := newProcessingFixture(t)
	storage, server, _ := operationFixtureServer(t, f)
	var items []jobs.ProcessingItem
	var batches []jobs.ProcessingBatch
	for _, format := range []string{"png", "jpeg"} {
		b, i := createOperationItem(t, f, server, jobs.TypeImageResize, fmt.Sprintf(`{"width":8,"height":8,"output_format":%q}`, format), v4Image(t, 16, 12, "png", 255))
		items = append(items, i)
		batches = append(batches, b)
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
	}
	worker := f.startWorker(t, "resize-worker", f.jobs, storage.Execute, func() {})
	f.waitForConsumers(t, 1)
	startV4Dispatcher(t, f.v3Fixture)
	for n, item := range items {
		job := f.waitForStatus(t, *item.JobID, jobs.StatusSucceeded)
		format := []string{"png", "jpeg"}[n]
		assertOperationDownload(t, server, job, format, 8, 6)
		page, err := f.jobs.ListProcessingItems(context.Background(), batches[n].ID, 20, "")
		if err != nil || page.Items[0].OutputURL != "/v1/jobs/"+job.ID+"/output" {
			t.Fatal("item output link", page, err)
		}
	}
	f.waitForACKs(t, 2)
	stopWorker(t, worker)
	f.waitForReady(t, 0)
	t.Log("resize PNG/JPEG: correct job/options/outbox, duplicate safety, real delivery, validated winning outputs and MIME/extensions")
}

func TestProcessingStudio2BResizeFencingAndAdmission(t *testing.T) {
	f := newProcessingFixture(t)
	storage, server, root := operationFixtureServer(t, f)
	ctx := context.Background()
	t.Run("fenced retry and winning output", func(t *testing.T) {
		_, item := createOperationItem(t, f, server, jobs.TypeImageResize, `{"width":8,"height":8,"output_format":"png"}`, v4Image(t, 16, 12, "png", 255))
		first, err := f.jobs.ClaimByID(ctx, *item.JobID, "resize-old")
		if err != nil {
			t.Fatal(err)
		}
		firstResult, err := storage.Execute(ctx, first)
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(filepath.Join(root, "outputs", first.ID, *first.AttemptID, "result.png"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, first.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = f.jobs.RecoverExpired(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET next_retry_at=clock_timestamp()-interval '1 second' WHERE id=$1`, first.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = f.jobs.ReleaseDue(ctx); err != nil {
			t.Fatal(err)
		}
		winner, err := f.jobs.ClaimByID(ctx, first.ID, "resize-new")
		if err != nil {
			t.Fatal(err)
		}
		if err = f.jobs.MarkSucceeded(ctx, first.ID, "resize-old", *first.AttemptID, firstResult); !errors.Is(err, jobs.ErrOwnershipLost) {
			t.Fatal("stale winner", err)
		}
		result, err := storage.Execute(ctx, winner)
		if err != nil {
			t.Fatal(err)
		}
		var metadata jobs.ImageResult
		_ = json.Unmarshal(result, &metadata)
		bad := metadata
		bad.MIMEType = "image/jpeg"
		badRaw, _ := json.Marshal(bad)
		if err = f.jobs.MarkSucceeded(ctx, winner.ID, "resize-new", *winner.AttemptID, badRaw); err == nil {
			t.Fatal("invalid result metadata committed")
		}
		if err = f.jobs.MarkSucceeded(ctx, winner.ID, "resize-new", *winner.AttemptID, result); err != nil {
			t.Fatal(err)
		}
		if err = f.jobs.MarkSucceeded(ctx, first.ID, "resize-old", *first.AttemptID, firstResult); !errors.Is(err, jobs.ErrOwnershipLost) {
			t.Fatal("stale overwrite after success", err)
		}
		if _, err = storage.Execute(ctx, first); err == nil {
			t.Fatal("candidate overwritten")
		}
		after, err := os.ReadFile(filepath.Join(root, "outputs", first.ID, *first.AttemptID, "result.png"))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("superseded output replaced")
		}
		winning := assertOperationDownload(t, server, f.getJob(t, winner.ID), "png", 8, 6)
		if winning.AttemptID != *winner.AttemptID {
			t.Fatal("download served stale candidate")
		}
	})
	t.Run("lease checked at deferred commit boundary", func(t *testing.T) {
		_, item := createOperationItem(t, f, server, jobs.TypeImageResize, `{"width":8,"height":8,"output_format":"png"}`, v4Image(t, 16, 12, "png", 255))
		job, err := f.jobs.ClaimByID(ctx, *item.JobID, "commit-worker")
		if err != nil {
			t.Fatal(err)
		}
		result, err := storage.Execute(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `UPDATE cloudforge.jobs SET lease_expires_at=clock_timestamp()+interval '500 milliseconds' WHERE id=$1`, job.ID); err != nil {
			t.Fatal(err)
		}
		tag, err := tx.Exec(ctx, `UPDATE cloudforge.jobs SET status='succeeded',result=$2,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND lease_expires_at>clock_timestamp()`, job.ID, result)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatal("statement lease precondition", err)
		}
		if _, err = tx.Exec(ctx, `UPDATE cloudforge.job_attempts SET outcome='succeeded',completed_at=clock_timestamp() WHERE attempt_id=$1`, *job.AttemptID); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `SELECT pg_sleep(0.6)`); err != nil {
			t.Fatal(err)
		}
		err = tx.Commit(ctx)
		var pgError *pgconn.PgError
		if !errors.As(err, &pgError) || pgError.ConstraintName != "image_terminal_ownership" {
			t.Fatal("expired commit accepted", err)
		}
		if got := f.getJob(t, job.ID); got.Status != jobs.StatusRunning {
			t.Fatal("failed commit changed job")
		}
		if err = f.jobs.MarkSucceeded(ctx, job.ID, "commit-worker", *job.AttemptID, result); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("larger output reservation survives finalized orphan", func(t *testing.T) {
		isolated, api, quotaRoot := operationFixtureServer(t, f)
		m := newManifest(1)
		m.Operation = jobs.TypeImageResize
		m.Options = json.RawMessage(`{"width":8,"height":8,"output_format":"png"}`)
		batch, _ := f.create(t, api, m)
		entry := f.item(t, batch.ID, m.Items[0].ID)
		data := v4Image(t, 16, 12, "png", 255)
		// Finalize without accepting to reproduce the upload/commit crash gap.
		input, err := isolated.SaveStableInput(ctx, bytes.NewReader(data), entry.InputID, "", jobs.MaxProcessedOutputBytes)
		if err != nil {
			t.Fatal(err)
		}
		fill, err := os.Create(filepath.Join(quotaRoot, "known-quota-fixture"))
		if err != nil {
			t.Fatal(err)
		}
		if err = fill.Truncate(images.MaxStorageBytes - input.Bytes - int64(jobs.MaxAttempts)*jobs.MaxProcessedOutputBytes - images.MaxInputBytes - int64(jobs.MaxAttempts)*images.MaxOutputBytes + 1); err != nil {
			t.Fatal(err)
		}
		_ = fill.Close()
		// A legacy admission must see the orphan's six MiB allowance, not the
		// thumbnail-only allowance, even though no job has committed yet.
		processingRequest(t, api, "POST", "/v1/images", "", data, 507)
		processingRequest(t, api, "PUT", contentPath(batch.ID, entry.ID), "", data, 202)
		if f.intentCount(t, entry.InputID) != 1 {
			t.Fatal("orphan replay duplicated intent")
		}
	})
}

func TestProcessingStudio2BConversionWorkflowAndResume(t *testing.T) {
	f := newProcessingFixture(t)
	storage, server, root := operationFixtureServer(t, f)
	var items []jobs.ProcessingItem
	for _, tc := range []struct {
		source, target string
		alpha          uint8
	}{
		{"jpeg", "png", 255}, {"png", "jpeg", 0}, {"jpeg", "jpeg", 255}, {"png", "png", 96},
	} {
		b, i := createOperationItem(t, f, server, jobs.TypeImageConvert, fmt.Sprintf(`{"output_format":%q}`, tc.target), v4Image(t, 8, 4, tc.source, tc.alpha))
		items = append(items, i)
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
	}
	// Resume an unsealed conversion batch using new API/storage handles.
	m := newManifest(1)
	m.Operation = jobs.TypeImageConvert
	m.Options = json.RawMessage(`{"output_format":"png"}`)
	batch, key := f.create(t, server, m)
	data := v4Image(t, 8, 4, "jpeg", 255)
	processingRequest(t, server, "PUT", contentPath(batch.ID, m.Items[0].ID), "", data, 202)
	server.Close()
	_ = storage.Close()
	storage, err := images.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	server = httptest.NewServer(httpapi.NewWithImages(jobs.NewService(jobs.NewStore(f.pool)), f.pool, f.logger, storage).Handler())
	t.Cleanup(server.Close)
	raw, _ := json.Marshal(m)
	var repeated jobs.ProcessingBatch
	_ = json.Unmarshal(processingRequest(t, server, "POST", "/v1/processing-batches", key, raw, 200), &repeated)
	if repeated.ID != batch.ID {
		t.Fatal("manifest changed across restart")
	}
	processingRequest(t, server, "PUT", contentPath(batch.ID, m.Items[0].ID), "", data, 200)
	resume := f.item(t, batch.ID, m.Items[0].ID)
	if f.intentCount(t, resume.InputID) != 1 {
		t.Fatal("resume duplicated job")
	}
	items = append(items, resume)
	processingRequest(t, server, "POST", "/v1/processing-batches/"+batch.ID+"/seal", "", nil, 200)
	w := f.startWorker(t, "convert-worker", f.jobs, storage.Execute, func() {})
	f.waitForConsumers(t, 1)
	startV4Dispatcher(t, f.v3Fixture)
	for n, item := range items {
		job := f.waitForStatus(t, *item.JobID, jobs.StatusSucceeded)
		format := []string{"png", "jpeg", "jpeg", "png", "png"}[n]
		assertOperationDownload(t, server, job, format, 8, 4)
	}
	f.waitForACKs(t, 5)
	stopWorker(t, w)
	f.waitForReady(t, 0)
	t.Log("four conversion pairs and resumed batch: one job per item, real broker ACKs, dimensions, MIME and extensions")
}

func TestProcessingStudio2BConversionFencing(t *testing.T) {
	f := newProcessingFixture(t)
	storage, server, root := operationFixtureServer(t, f)
	ctx := context.Background()
	_, item := createOperationItem(t, f, server, jobs.TypeImageConvert, `{"output_format":"jpeg"}`, v4Image(t, 8, 4, "png", 0))
	old, err := f.jobs.ClaimByID(ctx, *item.JobID, "same-convert-worker")
	if err != nil {
		t.Fatal(err)
	}
	oldResult, err := storage.Execute(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(root, "outputs", old.ID, *old.AttemptID, "result.jpg")
	before, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.jobs.RecoverExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET next_retry_at=clock_timestamp()-interval '1 second' WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.jobs.ReleaseDue(ctx); err != nil {
		t.Fatal(err)
	}
	winner, err := f.jobs.ClaimByID(ctx, old.ID, "same-convert-worker")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.jobs.MarkSucceeded(ctx, old.ID, "same-convert-worker", *old.AttemptID, oldResult); !errors.Is(err, jobs.ErrOwnershipLost) {
		t.Fatal("stale convert attempt won", err)
	}
	result, err := storage.Execute(ctx, winner)
	if err != nil {
		t.Fatal(err)
	}
	var invalid jobs.ImageResult
	_ = json.Unmarshal(result, &invalid)
	invalid.OutputRef = "../result.jpg"
	bad, _ := json.Marshal(invalid)
	if err = f.jobs.MarkSucceeded(ctx, winner.ID, "same-convert-worker", *winner.AttemptID, bad); err == nil {
		t.Fatal("unsafe output reference committed")
	}
	if err = f.jobs.MarkSucceeded(ctx, winner.ID, "same-convert-worker", *winner.AttemptID, result); err != nil {
		t.Fatal(err)
	}
	if err = f.jobs.MarkFailed(ctx, old.ID, "same-convert-worker", *old.AttemptID, "stale", "stale"); !errors.Is(err, jobs.ErrOwnershipLost) {
		t.Fatal("stale failure replaced winner")
	}
	winning := assertOperationDownload(t, server, f.getJob(t, old.ID), "jpeg", 8, 4)
	if winning.AttemptID != *winner.AttemptID {
		t.Fatal("served stale conversion")
	}
	after, err := os.ReadFile(oldPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("old candidate changed")
	}
	winningPath := filepath.Join(root, "outputs", winner.ID, *winner.AttemptID, "result.jpg")
	validBytes, err := os.ReadFile(winningPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(winningPath, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	processingRequest(t, server, "GET", "/v1/jobs/"+winner.ID+"/output", "", nil, 409)
	if err = os.WriteFile(winningPath, validBytes, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestProcessingStudio2BWorkerRetriesRemainBounded(t *testing.T) {
	f := newProcessingFixture(t)
	f.jobs = jobs.NewStoreWithPolicy(f.pool, 30*time.Second, 20*time.Millisecond, 40*time.Millisecond)
	storage, server, _ := operationFixtureServer(t, f)
	_, retry := createOperationItem(t, f, server, jobs.TypeImageConvert, `{"output_format":"png"}`, v4Image(t, 8, 4, "jpeg", 255))
	_, exhaust := createOperationItem(t, f, server, jobs.TypeImageResize, `{"width":4,"height":4,"output_format":"png"}`, v4Image(t, 8, 4, "png", 255))
	w := f.startWorker(t, "operation-retry-worker", f.jobs, func(ctx context.Context, job jobs.Job) (json.RawMessage, error) {
		if job.ID == *exhaust.JobID || (job.ID == *retry.JobID && job.AttemptCount == 1) {
			return nil, errors.New("deterministic recoverable I/O fixture")
		}
		return storage.Execute(ctx, job)
	}, func() {})
	f.waitForConsumers(t, 1)
	startV4Dispatcher(t, f.v3Fixture)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() { defer close(done); dispatcher.RunRecovery(ctx, f.jobs, 10*time.Millisecond, f.logger) }()
	passed := f.waitForStatus(t, *retry.JobID, jobs.StatusSucceeded)
	failed := f.waitForStatus(t, *exhaust.JobID, jobs.StatusFailed)
	if passed.AttemptCount != 2 || failed.AttemptCount != 3 {
		t.Fatal("retry bounds changed", passed.AttemptCount, failed.AttemptCount)
	}
	assertOperationDownload(t, server, passed, "png", 8, 4)
	var attempts, events int
	if err := f.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM cloudforge.job_attempts WHERE job_id=$1),(SELECT count(*) FROM cloudforge.outbox_events WHERE aggregate_id=$1)`, failed.ID).Scan(&attempts, &events); err != nil || attempts != 3 || events != 3 {
		t.Fatal("retry history", attempts, events, err)
	}
	f.waitForACKs(t, 5)
	stopWorker(t, w)
	f.waitForReady(t, 0)
}

func TestProcessingStudio2BExpiredFinalAttemptCanFail(t *testing.T) {
	f := newProcessingFixture(t)
	_, server, _ := operationFixtureServer(t, f)
	ctx := context.Background()
	_, item := createOperationItem(t, f, server, jobs.TypeImageConvert, `{"output_format":"png"}`, v4Image(t, 8, 4, "png", 255))
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := f.jobs.ClaimByID(ctx, *item.JobID, "abandoned-image"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, *item.JobID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.jobs.RecoverExpired(ctx); err != nil {
			t.Fatal("expired exhaustion blocked by terminal fence", err)
		}
		if attempt < 3 {
			if _, err := f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET next_retry_at=clock_timestamp()-interval '1 second' WHERE id=$1`, *item.JobID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.jobs.ReleaseDue(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	failed := f.getJob(t, *item.JobID)
	if failed.Status != jobs.StatusFailed || failed.AttemptCount != 3 {
		t.Fatal("abandoned retry exhaustion", failed)
	}
}
