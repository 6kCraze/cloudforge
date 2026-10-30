//go:build integration

package system_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/6kCraze/cloudforge/internal/database"
	"github.com/6kCraze/cloudforge/internal/httpapi"
	"github.com/6kCraze/cloudforge/internal/images"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/6kCraze/cloudforge/internal/outbox"
	cloudrabbit "github.com/6kCraze/cloudforge/internal/rabbitmq"
	"github.com/6kCraze/cloudforge/internal/testenv"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	amqp "github.com/rabbitmq/amqp091-go"
)

// This fixture never resets tables or purges queues. It rejects active test
// work and cleans up only IDs created here, leaving earlier records untouched.
type processingFixture struct {
	*v3Fixture
	batches, legacy, extraJobs []string
	before                     map[string]string
}

func newProcessingFixture(t *testing.T) *processingFixture {
	t.Helper()
	cfg, err := testenv.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	lock, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var locked bool
	if err = lock.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, integrationLockID).Scan(&locked); err != nil || !locked {
		lock.Release()
		t.Fatal("integration namespace in use", err)
	}
	t.Cleanup(func() {
		_, _ = lock.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, integrationLockID)
		lock.Release()
	})
	var active, unpublished, version int
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM cloudforge.jobs WHERE status IN ('queued','running','retry_wait')),
        (SELECT count(*) FROM cloudforge.outbox_events WHERE published_at IS NULL),(SELECT max(version_id) FROM public.goose_db_version WHERE is_applied)`).Scan(&active, &unpublished, &version)
	if err != nil || active != 0 || unpublished != 0 || version != 8 {
		t.Fatalf("test namespace not idle/migrated: active=%d unpublished=%d version=%d err=%v", active, unpublished, version, err)
	}
	conn, err := amqp.Dial(cfg.RabbitMQURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	admin, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	pub, err := cloudrabbit.Open(ctx, cfg.RabbitMQURL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pub.Close() })
	queue, err := admin.QueueInspect(cloudrabbit.QueueName)
	if err != nil || queue.Messages != 0 || queue.Consumers != 0 {
		t.Fatal("test queue is not idle", err)
	}
	f := &processingFixture{v3Fixture: &v3Fixture{cfg: cfg, pool: pool, jobs: jobs.NewStore(pool), outbox: outbox.NewStore(pool), publisher: pub, admin: admin, acks: make(chan struct{}, 64), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, before: map[string]string{}}
	for _, table := range []string{"jobs", "outbox_events", "job_attempts", "batches", "batch_images", "processing_batches", "processing_batch_items"} {
		var fingerprint string
		if err = pool.QueryRow(ctx, `SELECT md5(coalesce(string_agg(to_jsonb(t)::text,E'\n' ORDER BY to_jsonb(t)::text),'')) FROM cloudforge.`+table+` t`).Scan(&fingerprint); err != nil {
			t.Fatal(err)
		}
		f.before[table] = fingerprint
	}
	t.Cleanup(func() { f.cleanup(t) })
	return f
}
func (f *processingFixture) cleanup(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	queue, err := f.admin.QueueInspect(cloudrabbit.QueueName)
	if err != nil || queue.Messages != 0 || queue.Consumers != 0 {
		t.Error("owned fixture cleanup refused: queue not idle", err)
		return
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	rows, err := tx.Query(ctx, `SELECT job_id::text FROM cloudforge.processing_batch_items WHERE batch_id=ANY($1::uuid[]) AND job_id IS NOT NULL
        UNION SELECT job_id::text FROM cloudforge.batch_images WHERE batch_id=ANY($2::uuid[])`, f.batches, f.legacy)
	if err != nil {
		t.Error(err)
		return
	}
	owned := append([]string{}, f.extraJobs...)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		owned = append(owned, id)
	}
	rows.Close()
	if err != nil {
		t.Error(err)
		return
	}
	statements := []struct {
		sql string
		ids []string
	}{
		{`DELETE FROM cloudforge.processing_batch_items WHERE batch_id=ANY($1::uuid[])`, f.batches},
		{`DELETE FROM cloudforge.processing_batches WHERE id=ANY($1::uuid[])`, f.batches},
		{`DELETE FROM cloudforge.batch_images WHERE batch_id=ANY($1::uuid[])`, f.legacy},
		{`DELETE FROM cloudforge.batches WHERE id=ANY($1::uuid[])`, f.legacy},
		{`DELETE FROM cloudforge.job_attempts WHERE job_id=ANY($1::uuid[])`, owned},
		{`DELETE FROM cloudforge.outbox_events WHERE aggregate_id=ANY($1::uuid[])`, owned},
		{`DELETE FROM cloudforge.jobs WHERE id=ANY($1::uuid[])`, owned},
	}
	for _, q := range statements {
		if _, err = tx.Exec(ctx, q.sql, q.ids); err != nil {
			t.Error(err)
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Error(err)
		return
	}
	for table, want := range f.before {
		var got string
		if err = f.pool.QueryRow(ctx, `SELECT md5(coalesce(string_agg(to_jsonb(t)::text,E'\n' ORDER BY to_jsonb(t)::text),'')) FROM cloudforge.`+table+` t`).Scan(&got); err != nil || got != want {
			t.Errorf("pre-existing test records changed: %s %v", table, err)
		}
	}
}
func processingRequest(t *testing.T, server *httptest.Server, method, path, key string, body []byte, want int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		t.Fatalf("%s %s status=%d want=%d body=%s", method, path, response.StatusCode, want, raw)
	}
	return raw
}
func newManifest(n int) jobs.ProcessingManifest {
	m := jobs.ProcessingManifest{Operation: jobs.TypeImageThumbnail}
	for i := 0; i < n; i++ {
		m.Items = append(m.Items, jobs.ProcessingItemSpec{ID: uuid.NewString(), Name: fmt.Sprintf("image-%d.png", i)})
	}
	return m
}
func (f *processingFixture) create(t *testing.T, server *httptest.Server, m jobs.ProcessingManifest) (jobs.ProcessingBatch, string) {
	t.Helper()
	key := uuid.NewString()
	raw, _ := json.Marshal(m)
	var b jobs.ProcessingBatch
	if err := json.Unmarshal(processingRequest(t, server, "POST", "/v1/processing-batches", key, raw, 201), &b); err != nil {
		t.Fatal(err)
	}
	f.batches = append(f.batches, b.ID)
	return b, key
}
func contentPath(batch, item string) string {
	return "/v1/processing-batches/" + batch + "/items/" + item + "/content"
}
func (f *processingFixture) item(t *testing.T, batch, item string) jobs.ProcessingItem {
	t.Helper()
	got, err := f.jobs.GetProcessingItem(context.Background(), batch, item)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
func (f *processingFixture) intentCount(t *testing.T, input string) int {
	t.Helper()
	var count int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM cloudforge.jobs j JOIN cloudforge.outbox_events e ON e.aggregate_id=j.id
        WHERE j.payload->>'input_id'=$1 AND e.delivery_generation=0`, input).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestProcessingStudio2ABackend(t *testing.T) {
	f := newProcessingFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	storage, err := images.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, storage).Handler())
	t.Cleanup(func() { server.Close(); _ = storage.Close() })
	data := v4Image(t, 8, 4, "png", 255)

	t.Run("manifest idempotency bounded pagination and no premature completion", func(t *testing.T) {
		m := newManifest(25)
		b, key := f.create(t, server, m)
		raw, _ := json.Marshal(m)
		var replay jobs.ProcessingBatch
		_ = json.Unmarshal(processingRequest(t, server, "POST", "/v1/processing-batches", key, raw, 200), &replay)
		if b.ID != replay.ID || b.Expected != 25 || b.Missing != 25 || b.Complete {
			t.Fatal("manifest replay/counts")
		}
		m.Items[0].Name = "different"
		changed, _ := json.Marshal(m)
		processingRequest(t, server, "POST", "/v1/processing-batches", key, changed, 409)
		var page jobs.ProcessingItemsPage
		_ = json.Unmarshal(processingRequest(t, server, "GET", "/v1/processing-batches/"+b.ID+"/items", "", nil, 200), &page)
		if len(page.Items) != 20 || page.Next == "" {
			t.Fatal("default pagination")
		}
		var tail jobs.ProcessingItemsPage
		_ = json.Unmarshal(processingRequest(t, server, "GET", "/v1/processing-batches/"+b.ID+"/items?limit=20&after="+page.Next, "", nil, 200), &tail)
		if len(tail.Items) != 5 || tail.Next != "" {
			t.Fatal("tail pagination")
		}
		all := append(page.Items, tail.Items...)
		for i, item := range all {
			if item.ID != m.Items[i].ID || item.Position != i {
				t.Fatal("unstable ordering")
			}
		}
		processingRequest(t, server, "GET", "/v1/processing-batches/"+b.ID+"/items?limit=1000", "", nil, 400)
		processingRequest(t, server, "GET", "/v1/processing-batches/"+b.ID+"/items?after=bad", "", nil, 400)
		b2, _ := f.create(t, server, newManifest(1))
		processingRequest(t, server, "GET", "/v1/processing-batches/"+b2.ID+"/items?after="+page.Next, "", nil, 400)
		tooMany, _ := json.Marshal(newManifest(26))
		processingRequest(t, server, "POST", "/v1/processing-batches", uuid.NewString(), tooMany, 400)
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 409)
		processingRequest(t, server, "PUT", contentPath(b.ID, m.Items[0].ID), "", data, 202)
		item := f.item(t, b.ID, m.Items[0].ID)
		if f.intentCount(t, item.InputID) != 1 {
			t.Fatal("missing atomic intent")
		}
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", data, 200)
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", v4Image(t, 7, 4, "png", 255), 409)
		if f.intentCount(t, item.InputID) != 1 {
			t.Fatal("duplicate job")
		}
		summary, err := f.jobs.GetProcessingBatch(ctx, b.ID)
		if err != nil || summary.Accepted != 1 || summary.Missing != 24 || summary.Complete {
			t.Fatalf("partial summary %+v %v", summary, err)
		}
		for _, entry := range m.Items[1:] {
			processingRequest(t, server, "PUT", contentPath(b.ID, entry.ID), "", data, 202)
		}
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		full, e := f.jobs.GetProcessingBatch(ctx, b.ID)
		if e != nil || full.Accepted != 25 || full.Remaining != 0 || full.Complete {
			t.Fatal("25-item submission", full, e)
		}
	})

	t.Run("concurrent duplicate uploads across independent API instances", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		other, err := images.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		second := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, other).Handler())
		defer second.Close()
		start := make(chan struct{})
		results := make(chan int, 2)
		var wg sync.WaitGroup
		for _, s := range []*httptest.Server{server, second} {
			wg.Add(1)
			go func(s *httptest.Server) {
				defer wg.Done()
				<-start
				req, _ := http.NewRequest("PUT", s.URL+contentPath(b.ID, m.Items[0].ID), bytes.NewReader(data))
				res, e := s.Client().Do(req)
				if e != nil {
					results <- 0
					return
				}
				_ = res.Body.Close()
				results <- res.StatusCode
			}(s)
		}
		close(start)
		wg.Wait()
		close(results)
		statuses := map[int]int{}
		for status := range results {
			statuses[status]++
		}
		if statuses[202] != 1 || statuses[200] != 1 {
			t.Fatalf("concurrent results %v", statuses)
		}
		item := f.item(t, b.ID, m.Items[0].ID)
		if f.intentCount(t, item.InputID) != 1 {
			t.Fatal("duplicate concurrent intent")
		}
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", data, 200)
	})

	t.Run("streaming upload holds no PostgreSQL transaction", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		req, _ := http.NewRequest("PUT", server.URL+contentPath(b.ID, m.Items[0].ID), reader)
		result := make(chan error, 1)
		go func() {
			res, e := server.Client().Do(req)
			if e == nil {
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				if res.StatusCode != 202 {
					e = fmt.Errorf("stream status %d", res.StatusCode)
				}
			}
			result <- e
		}()
		if _, err := writer.Write(data[:10]); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			files, e := os.ReadDir(filepath.Join(root, "staging"))
			if e != nil {
				t.Fatal(e)
			}
			if len(files) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("upload did not stage")
			}
			time.Sleep(5 * time.Millisecond)
		}
		var transactions int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND state='idle in transaction'`).Scan(&transactions); err != nil || transactions != 0 {
			t.Fatal("transaction spans request body", transactions, err)
		}
		if _, err := writer.Write(data[10:]); err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("streaming upload did not finish")
		}
	})

	t.Run("invalid bytes limits rejection and corrected resubmission", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		path := contentPath(b.ID, m.Items[0].ID)
		processingRequest(t, server, "PUT", path, "", []byte("not an image"), 415)
		summary, err := f.jobs.GetProcessingBatch(ctx, b.ID)
		if err != nil || summary.Rejected != 1 || summary.Missing != 0 || summary.Remaining != 1 {
			t.Fatal("rejected counts", summary, err)
		}
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 409)
		processingRequest(t, server, "PUT", path, "", bytes.Repeat([]byte{0}, int(images.MaxInputBytes+1)), 413)
		header := bytes.Clone(data)
		binary.BigEndian.PutUint32(header[16:20], 4000)
		binary.BigEndian.PutUint32(header[20:24], 2001)
		binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))
		processingRequest(t, server, "PUT", path, "", header, 422)
		item := f.item(t, b.ID, m.Items[0].ID)
		if item.JobID != nil || f.intentCount(t, item.InputID) != 0 {
			t.Fatal("rejected item created intent")
		}
		processingRequest(t, server, "PUT", path, "", data, 202)
		item = f.item(t, b.ID, m.Items[0].ID)
		if item.State != "accepted" || item.RejectionCode != nil {
			t.Fatal("correction failed")
		}
	})

	t.Run("JPEG content uses the same thumbnail contract", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		processingRequest(t, server, "PUT", contentPath(b.ID, m.Items[0].ID), "", v4Image(t, 8, 4, "jpeg", 255), 202)
		item := f.item(t, b.ID, m.Items[0].ID)
		if item.Format == nil || *item.Format != "jpeg" || f.intentCount(t, item.InputID) != 1 {
			t.Fatal("JPEG admission", item)
		}
	})

	t.Run("finalized file transaction failure restart and reconciliation", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		item := f.item(t, b.ID, m.Items[0].ID)
		suffix := uuid.NewString()[:8]
		function := pgx.Identifier{"cloudforge", "test_2a_reject_" + suffix}.Sanitize()
		trigger := pgx.Identifier{"test_2a_reject_" + suffix}.Sanitize()
		sql := fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
            IF (SELECT payload->>'input_id' FROM cloudforge.jobs WHERE id=NEW.aggregate_id)='%s' THEN RAISE EXCEPTION '2A intent failure'; END IF; RETURN NEW; END $$;
            CREATE TRIGGER %s BEFORE INSERT ON cloudforge.outbox_events FOR EACH ROW EXECUTE FUNCTION %s()`, function, item.InputID, trigger, function)
		if _, err := f.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
		drop := func() {
			if _, err := f.pool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON cloudforge.outbox_events; DROP FUNCTION IF EXISTS %s()`, trigger, function)); err != nil {
				t.Error(err)
			}
		}
		defer drop()
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", data, 500)
		if got := f.item(t, b.ID, item.ID); got.State != "missing" || got.JobID != nil || f.intentCount(t, item.InputID) != 0 {
			t.Fatal("partial database acceptance")
		}
		before, err := os.ReadFile(filepath.Join(root, "inputs", item.InputID, "image"))
		if err != nil || !bytes.Equal(before, data) {
			t.Fatal("finalized orphan was not preserved")
		}
		drop()
		server.Close()
		_ = storage.Close()
		storage, err = images.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		// Fresh storage handle, store and HTTP server: no in-memory idempotency cache.
		server = httptest.NewServer(httpapi.NewWithImages(jobs.NewService(jobs.NewStore(f.pool)), f.pool, f.logger, storage).Handler())
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", v4Image(t, 7, 3, "png", 255), 409)
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", data, 202)
		if f.intentCount(t, item.InputID) != 1 {
			t.Fatal("reconciliation duplicated job")
		}
	})

	t.Run("lost successful response retries same durable item", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		handler := httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, storage).Handler()
		uncertain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler.ServeHTTP(discardProcessingResponse{w}, r)
			conn, _, e := w.(http.Hijacker).Hijack()
			if e == nil {
				_ = conn.Close()
			}
		}))
		defer uncertain.Close()
		req, _ := http.NewRequest("PUT", uncertain.URL+contentPath(b.ID, m.Items[0].ID), bytes.NewReader(data))
		if response, err := uncertain.Client().Do(req); err == nil {
			_ = response.Body.Close()
			t.Fatal("expected actual connection loss")
		}
		item := f.item(t, b.ID, m.Items[0].ID)
		if item.State != "accepted" || f.intentCount(t, item.InputID) != 1 {
			t.Fatal("acceptance did not commit")
		}
		processingRequest(t, server, "PUT", contentPath(b.ID, item.ID), "", data, 200)
		if replay := f.item(t, b.ID, item.ID); *replay.JobID != *item.JobID || f.intentCount(t, item.InputID) != 1 {
			t.Fatal("uncertain replay duplicated intent")
		}
	})

	t.Run("concurrent quota admission includes other retained bytes", func(t *testing.T) {
		quotaRoot := t.TempDir()
		a, err := images.Open(quotaRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		bstore, err := images.Open(quotaRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer bstore.Close()
		first := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, a).Handler())
		defer first.Close()
		second := httptest.NewServer(httpapi.NewWithImages(jobs.NewService(f.jobs), f.pool, f.logger, bstore).Handler())
		defer second.Close()
		m := newManifest(2)
		b, _ := f.create(t, first, m)
		file, err := os.Create(filepath.Join(quotaRoot, "known-quota-fixture"))
		if err != nil {
			t.Fatal(err)
		}
		if err = file.Truncate(images.MaxStorageBytes - images.MaxInputBytes - int64(jobs.MaxAttempts)*images.MaxOutputBytes); err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
		statuses := make(chan int, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, s := range []*httptest.Server{first, second} {
			wg.Add(1)
			go func(i int, s *httptest.Server) {
				defer wg.Done()
				<-start
				req, _ := http.NewRequest("PUT", s.URL+contentPath(b.ID, m.Items[i].ID), bytes.NewReader(data))
				res, e := s.Client().Do(req)
				if e != nil {
					statuses <- 0
					return
				}
				_ = res.Body.Close()
				statuses <- res.StatusCode
			}(i, s)
		}
		close(start)
		wg.Wait()
		close(statuses)
		counts := map[int]int{}
		for x := range statuses {
			counts[x]++
		}
		if counts[202] != 1 || counts[507] != 1 {
			t.Fatalf("quota requests %v", counts)
		}
		// This fixture uses another storage root and will not be sent to the
		// shared worker. Remove only its own unpublished intent and manifest.
		cleanupSingleProcessingBatch(t, f, b.ID)
	})

	t.Run("database enforces immutable manifests items and atomic intent", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		for _, sql := range []string{
			`UPDATE cloudforge.processing_batches SET expected_items=2 WHERE id=$1`,
			`UPDATE cloudforge.processing_batches SET operation='different' WHERE id=$1`,
			`UPDATE cloudforge.processing_batches SET submission_state='sealed',sealed_at=now() WHERE id=$1`,
			`UPDATE cloudforge.processing_batch_items SET position=2 WHERE batch_id=$1`,
		} {
			if _, err := f.pool.Exec(ctx, sql, b.ID); err == nil {
				t.Fatalf("constraint accepted %s", sql)
			}
		}
		processingRequest(t, server, "PUT", contentPath(b.ID, m.Items[0].ID), "", data, 202)
		taken := f.item(t, b.ID, m.Items[0].ID)
		other := newManifest(1)
		otherBatch, _ := f.create(t, server, other)
		_, uniqueErr := f.pool.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET state='accepted',job_id=$3,content_sha256=repeat('0',64),format='png',bytes=100,width=2,height=2,accepted_at=now() WHERE batch_id=$1 AND item_id=$2`, otherBatch.ID, other.Items[0].ID, *taken.JobID)
		var pgError *pgconn.PgError
		if !errors.As(uniqueErr, &pgError) || pgError.Code != "23505" {
			t.Fatal("accepted job association is not unique", uniqueErr)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET content_sha256=repeat('0',64) WHERE batch_id=$1`, b.ID); err == nil {
			t.Fatal("accepted bytes mutable")
		}
		if _, err := f.pool.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET state='rejected' WHERE batch_id=$1`, b.ID); err == nil {
			t.Fatal("accepted item downgraded")
		}
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO cloudforge.processing_batches(id,idempotency_key,manifest_sha256,operation,options,expected_items) VALUES($1,$2,repeat('0',64),'image.thumbnail','{}',1)`, uuid.NewString(), uuid.NewString())
		if err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err == nil {
			t.Fatal("incomplete manifest committed")
		}
		// Replacing a row with a different item UUID must not evade immutable
		// manifest IDs merely by restoring the same row count before commit.
		swap := newManifest(1)
		swapBatch, _ := f.create(t, server, swap)
		tx, err = f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM cloudforge.processing_batch_items WHERE batch_id=$1`, swapBatch.ID); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `INSERT INTO cloudforge.processing_batch_items(batch_id,item_id,position,original_name,input_id) VALUES($1,$2,0,'replacement',$3)`, swapBatch.ID, uuid.NewString(), uuid.NewString()); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err == nil {
			t.Fatal("manifest item UUID replaced")
		}
		noIntent := newManifest(1)
		empty, _ := f.create(t, server, noIntent)
		emptyItem := f.item(t, empty.ID, noIntent.Items[0].ID)
		for _, wrongPayload := range []bool{false, true} {
			tx, err = f.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			fakeJob := uuid.NewString()
			if _, err = tx.Exec(ctx, `INSERT INTO cloudforge.jobs(id,type,payload) VALUES($1,'image.thumbnail',jsonb_build_object('input_id',$2::text))`, fakeJob, emptyItem.InputID); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatal(err)
			}
			if wrongPayload {
				if _, err = tx.Exec(ctx, `INSERT INTO cloudforge.outbox_events(id,event_type,aggregate_id,payload) VALUES($1,'job.ready',$2,jsonb_build_object('job_id',$3::text))`, uuid.NewString(), fakeJob, uuid.NewString()); err != nil {
					_ = tx.Rollback(ctx)
					t.Fatal(err)
				}
			}
			if _, err = tx.Exec(ctx, `UPDATE cloudforge.processing_batch_items SET state='accepted',job_id=$3,content_sha256=repeat('0',64),format='png',bytes=100,width=2,height=2,accepted_at=now() WHERE batch_id=$1 AND item_id=$2`, empty.ID, emptyItem.ID, fakeJob); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err = tx.Commit(ctx); err == nil {
				t.Fatal("accepted item committed without matching outbox", wrongPayload)
			}
		}
	})

	t.Run("sealed failure summary remains distinct from success", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		processingRequest(t, server, "PUT", contentPath(b.ID, m.Items[0].ID), "", data, 202)
		item := f.item(t, b.ID, m.Items[0].ID)
		claimed, e := f.jobs.ClaimByID(ctx, *item.JobID, "2a-permanent-fixture")
		if e != nil {
			t.Fatal(e)
		}
		if e = f.jobs.MarkFailed(ctx, claimed.ID, "2a-permanent-fixture", *claimed.AttemptID, "permanent_fixture", "deliberate terminal failure"); e != nil {
			t.Fatal(e)
		}
		raw := processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		var failed jobs.ProcessingBatch
		_ = json.Unmarshal(raw, &failed)
		if !failed.Complete || failed.ProcessingState != "finished_with_failures" || failed.Failed != 1 || failed.Succeeded != 0 {
			t.Fatal("failure summary", failed)
		}
	})

	t.Run("real distributed thumbnail legacy workflow and sealed summaries", func(t *testing.T) {
		m := newManifest(1)
		b, _ := f.create(t, server, m)
		processingRequest(t, server, "PUT", contentPath(b.ID, m.Items[0].ID), "", data, 202)
		item := f.item(t, b.ID, m.Items[0].ID)
		started := make(chan struct{}, 1)
		gate, release := newGate()
		w := f.startWorker(t, "v4-worker", f.jobs, func(ctx context.Context, job jobs.Job) (json.RawMessage, error) {
			if job.ID == *item.JobID {
				started <- struct{}{}
				if err := waitGate(ctx, gate); err != nil {
					return nil, err
				}
			}
			return storage.Execute(ctx, job)
		}, release)
		f.waitForConsumers(t, 1)
		startV4Dispatcher(t, f.v3Fixture)
		select {
		case <-started:
		case <-time.After(8 * time.Second):
			t.Fatal("real item not delivered")
		}
		active, err := f.jobs.GetProcessingBatch(ctx, b.ID)
		if err != nil || active.Running != 1 || active.Complete {
			t.Fatal("running summary", active, err)
		}
		release()
		complete := f.waitForStatus(t, *item.JobID, jobs.StatusSucceeded)
		v4AssertThumbnail(t, server, complete, 8, 4, 255)
		unsealed, err := f.jobs.GetProcessingBatch(ctx, b.ID)
		if err != nil || unsealed.Complete || unsealed.ProcessingState != "awaiting_submission" {
			t.Fatal("unsealed marked complete", unsealed, err)
		}
		raw := processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		var sealed jobs.ProcessingBatch
		_ = json.Unmarshal(raw, &sealed)
		if !sealed.Complete || sealed.ProcessingState != "succeeded" {
			t.Fatal("sealed summary", sealed)
		}
		processingRequest(t, server, "POST", "/v1/processing-batches/"+b.ID+"/seal", "", nil, 200)
		legacy := postV4Batch(t, server, [][]byte{data, data, data, data}, 202)
		f.legacy = append(f.legacy, legacy.ID)
		for _, job := range legacy.Jobs {
			got := f.waitForStatus(t, job.ID, jobs.StatusSucceeded)
			v4AssertThumbnail(t, server, got, 8, 4, 255)
		}
		if got := getV4Batch(t, server, legacy.ID); got.Succeeded != 4 {
			t.Fatal("legacy regression")
		}
		// Every newly accepted item must process, including prior subtests.
		accepted := 0
		for _, id := range f.batches {
			page, e := f.jobs.ListProcessingItems(ctx, id, 25, "")
			if errors.Is(e, jobs.ErrNotFound) {
				continue
			}
			if e != nil {
				t.Fatal(e)
			}
			for _, entry := range page.Items {
				if entry.JobID != nil {
					accepted++
					want := jobs.StatusSucceeded
					if entry.JobStatus != nil && *entry.JobStatus == jobs.StatusFailed {
						want = jobs.StatusFailed
					}
					f.waitForStatus(t, *entry.JobID, want)
				}
			}
		}
		f.waitForACKs(t, accepted+4)
		stopWorker(t, w)
		f.waitForReady(t, 0)
		t.Log("real outbox -> RabbitMQ -> one manual-ACK worker -> fenced thumbnail; legacy four-image workflow passed")
	})
}

type discardProcessingResponse struct{ http.ResponseWriter }

func (discardProcessingResponse) WriteHeader(int)             {}
func (discardProcessingResponse) Write(b []byte) (int, error) { return len(b), nil }

func cleanupSingleProcessingBatch(t *testing.T, f *processingFixture, id string) {
	t.Helper()
	ctx := context.Background()
	itemPage, err := f.jobs.ListProcessingItems(ctx, id, 25, "")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `DELETE FROM cloudforge.processing_batch_items WHERE batch_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM cloudforge.processing_batches WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for _, i := range itemPage.Items {
		if i.JobID != nil {
			if _, err = tx.Exec(ctx, `DELETE FROM cloudforge.outbox_events WHERE aggregate_id=$1`, *i.JobID); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, `DELETE FROM cloudforge.jobs WHERE id=$1`, *i.JobID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProcessingStudio2AExistingRecoveryFencing(t *testing.T) {
	f := newProcessingFixture(t)
	ctx := context.Background()
	// One synthetic job with one hash iteration; state changes are deterministic
	// SQL clock adjustments, not killed processes or CPU-heavy work.
	j, err := f.jobs.Create(ctx, jobs.CreateInput{Type: jobs.TypeSyntheticSHA256, Payload: jobs.SHA256Payload{Text: "2A fence regression", Iterations: 1}})
	if err != nil {
		t.Fatal(err)
	}
	f.extraJobs = append(f.extraJobs, j.ID)
	old, err := f.jobs.ClaimByID(ctx, j.ID, "studio-fence")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.jobs.Heartbeat(ctx, j.ID, "studio-fence", *old.AttemptID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.jobs.RecoverExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if err = f.jobs.MarkSucceeded(ctx, j.ID, "studio-fence", *old.AttemptID, json.RawMessage(`{}`)); !errors.Is(err, jobs.ErrOwnershipLost) {
		t.Fatal("expired completion accepted", err)
	}
	if err = f.jobs.Heartbeat(ctx, j.ID, "studio-fence", *old.AttemptID); !errors.Is(err, jobs.ErrOwnershipLost) {
		t.Fatal("expired heartbeat accepted", err)
	}
	for attempt := 2; attempt <= 3; attempt++ {
		if _, err = f.pool.Exec(ctx, `UPDATE cloudforge.jobs SET next_retry_at=clock_timestamp()-interval '1 second' WHERE id=$1`, j.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = f.jobs.ReleaseDue(ctx); err != nil {
			t.Fatal(err)
		}
		claimed, e := f.jobs.ClaimByID(ctx, j.ID, "studio-fence")
		if e != nil {
			t.Fatal(e)
		}
		if err = f.jobs.MarkFailed(ctx, j.ID, "studio-fence", *old.AttemptID, "x", "stale"); !errors.Is(err, jobs.ErrOwnershipLost) {
			t.Fatal("stale attempt overwrote current owner")
		}
		state, e := f.jobs.ScheduleRetry(ctx, j.ID, "studio-fence", *claimed.AttemptID, "temporary", "recoverable fixture")
		if e != nil {
			t.Fatal(e)
		}
		if (attempt == 2 && state != jobs.StatusRetryWait) || (attempt == 3 && state != jobs.StatusFailed) {
			t.Fatal("retry bound changed", state)
		}
	}
	var attempts, events int
	if err = f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM cloudforge.job_attempts WHERE job_id=$1),(SELECT count(*) FROM cloudforge.outbox_events WHERE aggregate_id=$1)`, j.ID).Scan(&attempts, &events); err != nil || attempts != 3 || events != 3 {
		t.Fatal("recovery history", attempts, events, err)
	}
	t.Log("lease heartbeat, expired recovery, redispatch intent, stale completion/heartbeat/failure fencing and three-attempt exhaustion passed")
}
