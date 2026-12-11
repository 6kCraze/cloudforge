package benchmark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const queueName = "cloudforge.jobs.v1"

type brokerObserver struct {
	base, user, password string
	client               *http.Client
}

func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects forbidden") }}
}
func newBroker(t Targets) *brokerObserver {
	u, _ := url.Parse(t.Broker)
	pw, _ := u.User.Password()
	return &brokerObserver{strings.TrimRight(t.Management, "/"), u.User.Username(), pw, newHTTPClient()}
}
func (b *brokerObserver) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base+path, nil)
	if err != nil {
		return errors.New("invalid management request")
	}
	req.SetBasicAuth(b.user, b.password)
	resp, err := b.client.Do(req)
	if err != nil {
		return errors.New("benchmark management API unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("benchmark management API access failed; check dedicated management permissions and topology")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
		return errors.New("invalid management response")
	}
	return nil
}

type consumer struct {
	Tag      string                       `json:"consumer_tag"`
	Ack      bool                         `json:"ack_required"`
	Prefetch int                          `json:"prefetch_count"`
	Queue    struct{ Name, Vhost string } `json:"queue"`
	Channel  struct {
		User string `json:"user"`
	} `json:"channel_details"`
}

func VerifyWorkers(expected []string, alive bool, consumers []consumer) WorkerEvidence {
	w := WorkerEvidence{UTC: time.Now().UTC(), ExpectedTags: append([]string(nil), expected...), OwnedProcessesAlive: alive}
	w.Verified = alive && len(consumers) == len(expected) && len(expected) > 0
	for _, c := range consumers {
		w.ObservedTags = append(w.ObservedTags, c.Tag)
		if !c.Ack || c.Prefetch != 1 || c.Queue.Name != queueName || c.Queue.Vhost != Namespace || c.Channel.User != Namespace {
			w.Verified = false
		}
	}
	sort.Strings(w.ExpectedTags)
	sort.Strings(w.ObservedTags)
	if strings.Join(w.ExpectedTags, "\x00") != strings.Join(w.ObservedTags, "\x00") {
		w.Verified = false
	}
	return w
}

func (b *brokerObserver) consumers(ctx context.Context) ([]consumer, error) {
	var v []consumer
	err := b.get(ctx, "/api/consumers/"+Namespace, &v)
	return v, err
}
func (b *brokerObserver) preflight(ctx context.Context) (string, error) {
	var identity struct {
		Name string
		Tags json.RawMessage
	}
	if err := b.get(ctx, "/api/whoami", &identity); err != nil {
		return "", err
	}
	var tags []string
	if json.Unmarshal(identity.Tags, &tags) != nil {
		var s string
		if json.Unmarshal(identity.Tags, &s) != nil {
			return "", errors.New("cannot verify broker account tags")
		}
		tags = strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	}
	if identity.Name != Namespace || len(tags) != 1 || tags[0] != "management" {
		return "", errors.New("use only the dedicated benchmark management user, without administrator/monitoring tags")
	}
	var vhosts []struct{ Name string }
	if err := b.get(ctx, "/api/vhosts?columns=name", &vhosts); err != nil {
		return "", err
	}
	if len(vhosts) != 1 || vhosts[0].Name != Namespace {
		return "", errors.New("benchmark user must have access only to the benchmark vhost")
	}
	var q struct {
		Durable   bool
		Ready     *int `json:"messages_ready"`
		Unacked   *int `json:"messages_unacknowledged"`
		Consumers *int `json:"consumers"`
	}
	if err := b.get(ctx, "/api/queues/"+Namespace+"/"+queueName, &q); err != nil {
		return "", err
	}
	if !q.Durable || q.Ready == nil || q.Unacked == nil || q.Consumers == nil || *q.Ready != 0 || *q.Unacked != 0 || *q.Consumers != 0 {
		return "", errors.New("benchmark queue must be durable, idle, empty, and observable; no purge is attempted")
	}
	c, err := b.consumers(ctx)
	if err != nil || len(c) != 0 {
		return "", errors.New("benchmark vhost has existing consumers or cannot be verified")
	}
	var overview struct {
		Version string `json:"rabbitmq_version"`
	}
	if err := b.get(ctx, "/api/overview", &overview); err != nil {
		return "", err
	}
	return overview.Version, nil
}

func connectObserver(ctx context.Context, t Targets) (*pgx.Conn, string, error) {
	cfg, err := pgx.ParseConfig(t.Database)
	if err != nil {
		return nil, "", errors.New("invalid benchmark PostgreSQL configuration")
	}
	cfg.ConnectTimeout = 3 * time.Second
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, "", errors.New("benchmark PostgreSQL connection failed")
	}
	fail := func(msg string) (*pgx.Conn, string, error) {
		_ = conn.Close(context.Background())
		return nil, "", errors.New(msg)
	}
	var database, user, version string
	var privileged, owner, createDB, createSchema bool
	err = conn.QueryRow(ctx, `SELECT current_database(),current_user,version(),
        r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
          OR EXISTS(SELECT 1 FROM pg_auth_members WHERE member=r.oid),
        d.datdba=r.oid,has_database_privilege(current_database(),'CREATE'),has_schema_privilege('cloudforge','CREATE')
        FROM pg_roles r JOIN pg_database d ON d.datname=current_database() WHERE r.rolname=current_user`).Scan(&database, &user, &version, &privileged, &owner, &createDB, &createSchema)
	if err != nil || database != Namespace || user != Namespace || privileged || owner || createDB || createSchema {
		return fail("benchmark runtime role must be restricted, non-owning, and unable to create database/schema objects")
	}
	var schema int
	if err = conn.QueryRow(ctx, `SELECT COALESCE(MAX(version_id) FILTER (WHERE is_applied),0) FROM public.goose_db_version`).Scan(&schema); err != nil || schema != 7 {
		return fail("benchmark schema must already match release migration 7; no migrations are run")
	}
	if err = databaseIdle(ctx, conn); err != nil {
		return fail(err.Error())
	}
	return conn, version, nil
}

func databaseIdle(ctx context.Context, conn *pgx.Conn) error {
	var busy int
	err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM cloudforge.jobs WHERE status NOT IN ('succeeded','failed'))
        +(SELECT count(*) FROM cloudforge.outbox_events WHERE published_at IS NULL)
        +(SELECT COALESCE(sum(numbackends),0) FROM pg_stat_database WHERE datname IN ('cloudforge','cloudforge_test'))`).Scan(&busy)
	if err != nil || busy != 0 {
		return errors.New("development/test connections or unfinished benchmark work found; stop/review it manually, without resetting data")
	}
	return nil
}

type BatchResponse struct {
	ID    string `json:"id"`
	Count int    `json:"job_count"`
	Jobs  []struct {
		ID      string `json:"id"`
		InputID string `json:"input_id"`
		Name    string `json:"original_name"`
		Type    string `json:"type"`
		Status  string `json:"status"`
		Format  string `json:"format"`
		Bytes   int64  `json:"bytes"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
	} `json:"jobs"`
}

func canonicalID(s string) bool { id, e := uuid.Parse(s); return e == nil && id.String() == s }

func MapBatch(runID string, expected []Fixture, response BatchResponse, prior []Job) ([]Job, error) {
	if !canonicalID(response.ID) || response.Count != len(expected) || len(response.Jobs) != len(expected) {
		return nil, errors.New("batch response count or identity mismatch")
	}
	byName := map[string]Fixture{}
	seenJobs := map[string]bool{}
	seenInputs := map[string]bool{}
	for _, f := range expected {
		if _, ok := byName[runID+"-"+f.Name]; ok {
			return nil, errors.New("duplicate fixture")
		}
		byName[runID+"-"+f.Name] = f
	}
	for _, j := range prior {
		seenJobs[j.ID] = true
		seenInputs[j.InputID] = true
	}
	var mapped []Job
	for _, j := range response.Jobs {
		f, ok := byName[j.Name]
		if !ok || !canonicalID(j.ID) || !canonicalID(j.InputID) || seenJobs[j.ID] || seenInputs[j.InputID] || j.Type != "image.thumbnail" || j.Format != f.Format || j.Bytes != f.Bytes || j.Width != f.Width || j.Height != f.Height {
			return nil, errors.New("returned job does not map uniquely to the submitted fixture")
		}
		seenJobs[j.ID] = true
		seenInputs[j.InputID] = true
		delete(byName, j.Name)
		mapped = append(mapped, Job{ID: j.ID, BatchID: response.ID, InputID: j.InputID, Fixture: f.Name, Status: j.Status})
	}
	return mapped, nil
}

func snapshot(ctx context.Context, conn *pgx.Conn, runID string, fixtures []Fixture) ([]Job, []Attempt, error) {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, nil, errors.New("database observation unavailable")
	}
	defer tx.Rollback(context.Background())
	rows, err := tx.Query(ctx, `SELECT j.id::text,i.batch_id::text,i.input_id::text,i.original_name,j.status,j.attempt_count,j.claimed_by,j.created_at,j.started_at,j.completed_at,j.error_code,
        j.type,j.payload->>'input_id',i.format,i.bytes,i.width,i.height,j.attempt_id::text,j.result
        FROM cloudforge.batch_images i JOIN cloudforge.jobs j ON j.id=i.job_id
        WHERE i.original_name LIKE $1 ORDER BY j.id LIMIT 26`, runID+"-%")
	if err != nil {
		return nil, nil, errors.New("cannot observe run jobs")
	}
	byName := map[string]Fixture{}
	for _, f := range fixtures {
		byName[runID+"-"+f.Name] = f
	}
	var result []Job
	var ids []string
	seen := map[string]bool{}
	for rows.Next() {
		var j Job
		var name, kind, payloadID, format string
		var bytes int64
		var width, height int
		var resultJSON []byte
		if err := rows.Scan(&j.ID, &j.BatchID, &j.InputID, &name, &j.Status, &j.Attempts, &j.Worker, &j.Created, &j.Started, &j.Completed, &j.ErrorCode, &kind, &payloadID, &format, &bytes, &width, &height, &j.AttemptID, &resultJSON); err != nil {
			rows.Close()
			return nil, nil, errors.New("invalid job observation")
		}
		f, ok := byName[name]
		if !ok || seen[name] || payloadID != j.InputID || kind != "image.thumbnail" || f.Bytes != bytes || f.Format != format || f.Width != width || f.Height != height {
			rows.Close()
			return nil, nil, errors.New("database input-to-job mapping mismatch")
		}
		seen[name] = true
		if len(resultJSON) > 0 && json.Unmarshal(resultJSON, &j.Output) != nil {
			rows.Close()
			return nil, nil, errors.New("invalid persisted thumbnail result")
		}
		j.Fixture = f.Name
		result = append(result, j)
		ids = append(ids, j.ID)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, errors.New("job observation interrupted")
	}
	rows.Close()
	var attempts []Attempt
	if len(ids) > 0 {
		rows, err = tx.Query(ctx, `SELECT attempt_id::text,job_id::text,attempt_number,worker_id,outcome,started_at,completed_at,error_code,retry_decision FROM cloudforge.job_attempts WHERE job_id=ANY($1::uuid[]) ORDER BY job_id,attempt_number`, ids)
		if err != nil {
			return nil, nil, errors.New("cannot observe persisted attempt history")
		}
		for rows.Next() {
			var a Attempt
			if err := rows.Scan(&a.ID, &a.JobID, &a.Number, &a.Worker, &a.Outcome, &a.Started, &a.Completed, &a.ErrorCode, &a.RetryDecision); err != nil {
				rows.Close()
				return nil, nil, errors.New("invalid attempt observation")
			}
			attempts = append(attempts, a)
		}
		if err = rows.Err(); err != nil {
			return nil, nil, errors.New("attempt observation interrupted")
		}
		rows.Close()
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, errors.New("observation snapshot failed")
	}
	return result, attempts, nil
}
