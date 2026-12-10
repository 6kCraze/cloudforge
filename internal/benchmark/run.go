package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type ownedProcess struct {
	service, workerID string
	cmd               *exec.Cmd
	done              chan struct{}
}

func (p *ownedProcess) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}
func allAlive(children []*ownedProcess) bool {
	for _, p := range children {
		if !p.alive() {
			return false
		}
	}
	return true
}

func startOwned(group *processGroup, bin, service, workerID string, env []string) (*ownedProcess, error) {
	cmd := exec.Command(filepath.Join(bin, service+".exe"))
	cmd.Env = append(append([]string(nil), env...), "WORKER_ID="+workerID)
	cmd.Dir = bin
	configureChild(cmd)
	if err := cmd.Start(); err != nil {
		return nil, errors.New("cannot start pinned engine child")
	}
	if err := group.attach(cmd.Process); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	p := &ownedProcess{service, workerID, cmd, make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	return p, nil
}

func stopOwned(children []*ownedProcess) (e CleanupEvidence) {
	e.OwnedProcesses = len(children)
	defer func() {
		e.AllExited = true
		for _, p := range children {
			if p.alive() {
				e.AllExited = false
			}
		}
	}()
	for _, p := range children {
		if p.alive() {
			interruptChild(p.cmd.Process)
		}
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, p := range children {
		select {
		case <-p.done:
		case <-deadline.C:
			for _, remaining := range children {
				if remaining.alive() {
					e.Forced = true
					_ = remaining.cmd.Process.Kill()
				}
			}
			for _, remaining := range children {
				select {
				case <-remaining.done:
				case <-time.After(time.Second):
				}
			}
			return
		}
	}
	return
}

func checkResources(children []*ownedProcess, start time.Time, m *Manifest) error {
	var working uint64
	for _, p := range children {
		if !p.alive() {
			return errors.New("owned_process_exited")
		}
		s, err := sampleProcess(p.cmd.Process.Pid)
		if err != nil {
			return errors.New("resource_observation_unavailable")
		}
		s.Service = p.service
		if p.workerID != "" {
			s.Service = p.workerID
		}
		s.UTC = time.Now().UTC()
		s.ElapsedMS = float64(time.Since(start)) / float64(time.Millisecond)
		m.Resources = append(m.Resources, s)
		working += s.WorkingSetBytes
	}
	if working > maximumOwnedWorkingSet {
		return errors.New("owned_working_set_budget_exceeded")
	}
	env, err := machineEnvironment(os.TempDir())
	if err != nil {
		return errors.New("machine_resource_observation_unavailable")
	}
	if err = ResourcePreflight(env); err != nil {
		return errors.New("free_memory_or_disk_below_safety_floor")
	}
	return nil
}

func observeWorkers(ctx context.Context, b *brokerObserver, children []*ownedProcess, tags []string) (WorkerEvidence, error) {
	consumers, err := b.consumers(ctx)
	if err != nil {
		return WorkerEvidence{UTC: time.Now().UTC(), ExpectedTags: tags}, err
	}
	w := VerifyWorkers(tags, allAlive(children), consumers)
	for _, p := range children {
		if p.workerID != "" {
			w.Processes = append(w.Processes, WorkerProcess{p.workerID, p.cmd.Process.Pid, p.alive()})
		}
	}
	return w, nil
}

func waitReady(ctx context.Context, client *http.Client, base string, api *ownedProcess, port int) error {
	for ctx.Err() == nil {
		if !api.alive() {
			return errors.New("api_exited_before_ready")
		}
		if ownsListener(api.cmd.Process.Pid, port) {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/readyz", nil)
			resp, err := client.Do(req)
			if err == nil {
				var v struct{ Status string }
				decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v)
				_ = resp.Body.Close()
				if resp.StatusCode == 200 && decodeErr == nil && v.Status == "ready" && api.alive() {
					return nil
				}
			}
		}
		if err := pause(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("api_readiness_timed_out")
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func upload(ctx context.Context, client *http.Client, base, dir, runID string, fixtures []Fixture) (BatchResponse, error) {
	// At most four fixtures of at most 256 KiB: explicitly bounded multipart
	// buffering avoids a leaking pipe writer when a server rejects an upload.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, fixture := range fixtures {
		current, err := InspectFixture(dir, fixture.Name)
		if err != nil || current != fixture {
			return BatchResponse{}, errors.New("fixture_changed_before_upload")
		}
		part, err := writer.CreateFormFile("images", runID+"-"+fixture.Name)
		if err != nil {
			return BatchResponse{}, errors.New("multipart_creation_failed")
		}
		f, err := os.Open(filepath.Join(dir, fixture.Name))
		if err != nil {
			return BatchResponse{}, errors.New("fixture_unreadable")
		}
		_, copyErr := io.Copy(part, io.LimitReader(f, 256<<10+1))
		_ = f.Close()
		if copyErr != nil {
			return BatchResponse{}, errors.New("fixture_read_failed")
		}
	}
	if err := writer.Close(); err != nil {
		return BatchResponse{}, errors.New("multipart_creation_failed")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/batches", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return BatchResponse{}, errors.New("submission_outcome_uncertain")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 202 {
		return BatchResponse{}, errors.New("submission_not_accepted_do_not_resubmit")
	}
	var result BatchResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&result) != nil {
		return BatchResponse{}, errors.New("submission_response_invalid_or_uncertain")
	}
	return result, nil
}

func validateOutputs(ctx context.Context, client *http.Client, base, storage string, m *Manifest, fixtures []Fixture) error {
	byName := map[string]Fixture{}
	for _, f := range fixtures {
		byName[f.Name] = f
	}
	for i := range m.Jobs {
		j := &m.Jobs[i]
		f, ok := byName[j.Fixture]
		if !ok {
			return errors.New("fixture_mapping_lost")
		}
		inputHash, err := fileHash(filepath.Join(storage, "inputs", j.InputID, "image"))
		if err != nil || inputHash != f.SHA256 {
			return errors.New("stored_input_hash_mismatch")
		}
		if j.Status != "succeeded" {
			continue
		}
		if j.Output == nil || j.AttemptID == nil || j.Output.ID != j.ID || j.Output.AttemptID != *j.AttemptID || j.Output.Format != "png" || j.Output.Bytes <= 0 || j.Output.Bytes > 512<<10 {
			return errors.New("persisted_output_metadata_invalid")
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/jobs/"+j.ID+"/thumbnail", nil)
		resp, err := client.Do(req)
		if err != nil {
			return errors.New("thumbnail_download_failed")
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 512<<10+1))
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || readErr != nil || len(data) == 0 || len(data) > 512<<10 || resp.Header.Get("Content-Type") != "image/png" {
			return errors.New("thumbnail_response_invalid")
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "png" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 320 || cfg.Height > 320 || cfg.Width != j.Output.Width || cfg.Height != j.Output.Height || int64(len(data)) != j.Output.Bytes {
			return errors.New("thumbnail_dimensions_invalid")
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return errors.New("thumbnail_decode_failed")
		}
		j.OutputVerified = true
	}
	return nil
}

func runtimeEnvironment(t Targets, port int, storage string) ([]string, map[string]string) {
	values := map[string]string{"DATABASE_URL": t.Database, "RABBITMQ_URL": t.Broker, "HTTP_PORT": strconv.Itoa(port), "STORAGE_ROOT": storage, "APP_ENV": "benchmark", "WORKER_LEASE_DURATION": "30s", "WORKER_HEARTBEAT_INTERVAL": "5s", "RETRY_BASE_DELAY": "1s", "RETRY_MAX_DELAY": "4s", "RECOVERY_POLL_INTERVAL": "500ms", "DISPATCHER_POLL_INTERVAL": "500ms", "DISPATCHER_CONFIRM_TIMEOUT": "5s", "DISPATCHER_BACKOFF_MIN": "250ms", "DISPATCHER_BACKOFF_MAX": "5s", "WORKER_BACKOFF_MIN": "250ms", "WORKER_BACKOFF_MAX": "5s", "GOMAXPROCS": "1"}
	// A single GOMAXPROCS value; inherited application/test/PG environment is not passed.
	var env []string
	for _, e := range buildEnvironment() {
		if !strings.HasPrefix(e, "GOMAXPROCS=") {
			env = append(env, e)
		}
	}
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	return env, values
}

func runExperiment(parent context.Context, o Options, t Targets, session, bin string, baseManifest Manifest, env Environment, hashes map[string]string, conn *pgx.Conn, b *brokerObserver) (result Manifest, err error) {
	m := baseManifest
	m.RunID = uuid.NewString()
	m.Images = o.Images
	m.Workers = o.Workers
	m.Profile = o.Profile
	m.Kind = "benchmark"
	if o.Smoke {
		m.Kind = "smoke"
	}
	m.Status = "preparing"
	m.StartedUTC = time.Now().UTC()
	m.BinarySHA256 = hashes
	dir := filepath.Join(session, "results", m.RunID)
	storage := filepath.Join(session, "storage", m.RunID)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return m, err
	}
	if err = os.MkdirAll(storage, 0700); err != nil {
		return m, err
	}
	fixtures, err := GenerateFixtures(filepath.Join(session, "fixtures-"+m.RunID), o.Images)
	if err != nil {
		return m, err
	}
	fixtureDir := filepath.Join(session, "fixtures-"+m.RunID)
	group, err := newProcessGroup()
	if err != nil {
		return m, err
	}
	defer group.close()
	var children []*ownedProcess
	var start time.Time
	var workCause error
	defer func() {
		if m.Status != "completed" && m.Status != "completed_with_failures" {
			// Preserve a final read-only snapshot after uncertainty; never retry POST.
			captureCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			jobs, attempts, e := snapshot(captureCtx, conn, m.RunID, fixtures)
			cancel()
			if e == nil {
				verified := map[string]bool{}
				for _, j := range m.Jobs {
					verified[j.ID] = j.OutputVerified
				}
				for i := range jobs {
					jobs[i].OutputVerified = verified[jobs[i].ID]
				}
				m.Jobs, m.Attempts = jobs, attempts
			} else {
				m.Issues = append(m.Issues, "final_snapshot_unavailable")
			}
			if !start.IsZero() {
				m.ElapsedMS = float64(time.Since(start)) / float64(time.Millisecond)
			}
			var cause error
			if !start.IsZero() {
				cause = workCause
			} else {
				cause = parent.Err()
			}
			terminal := 0
			for _, j := range m.Jobs {
				if j.Status == "succeeded" || j.Status == "failed" {
					terminal++
				}
			}
			m.Status = Classify(cause, m.Images, len(m.Jobs), terminal, err != nil)
		}
		ended := time.Now().UTC()
		if !start.IsZero() {
			ended = m.StartedUTC.Add(time.Duration(m.ElapsedMS * float64(time.Millisecond)))
		}
		m.EndedUTC = &ended
		m.Cleanup = stopOwned(children)
		if !m.Cleanup.AllExited {
			m.Issues = append(m.Issues, "child_cleanup_unverified")
			m.Status = "failed"
			if err == nil {
				err = errors.New("child_cleanup_unverified")
			}
		}
		if exportErr := Export(dir, m, env, fixtures); exportErr != nil {
			err = errors.New("artifact_export_failed; retained evidence may be incomplete")
		}
		result = m
	}()
	if err = Export(dir, m, env, fixtures); err != nil {
		return m, err
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return m, errors.New("no_benchmark_port_available")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := newHTTPClient()
	defer client.CloseIdleConnections()
	childEnv, privateValues := runtimeEnvironment(t, port, storage)
	// Private configuration is outside the publishable results directory.
	if err = jsonFile(filepath.Join(session, "private"), m.RunID+".json", privateValues); err != nil {
		return m, err
	}
	setupCtx, cancelSetup := context.WithTimeout(parent, 30*time.Second)
	defer cancelSetup()
	api, e := startOwned(group, bin, "api", "", childEnv)
	if e != nil {
		return m, e
	}
	children = append(children, api)
	if err = waitReady(setupCtx, client, base, api, port); err != nil {
		return m, err
	}
	dispatcher, e := startOwned(group, bin, "dispatcher", "", childEnv)
	if e != nil {
		return m, e
	}
	children = append(children, dispatcher)
	var tags []string
	for i := 0; i < o.Workers; i++ {
		id := fmt.Sprintf("bench-%s-%d", m.RunID, i+1)
		worker, e := startOwned(group, bin, "worker", id, childEnv)
		if e != nil {
			return m, e
		}
		children = append(children, worker)
		tags = append(tags, "cloudforge-worker-"+id)
	}
	for {
		w, e := observeWorkers(setupCtx, b, children, tags)
		if e == nil && w.Verified {
			m.WorkerEvidence = append(m.WorkerEvidence, w)
			break
		}
		if !allAlive(children) {
			return m, errors.New("process_exited_during_setup")
		}
		if err = pause(setupCtx, 250*time.Millisecond); err != nil {
			return m, errors.New("consumer_verification_timed_out")
		}
	}
	if !ownsListener(api.cmd.Process.Pid, port) {
		return m, errors.New("api_listener_ownership_unverified")
	}
	workCtx, cancelWork := context.WithTimeout(parent, o.Timeout)
	defer func() { workCause = workCtx.Err(); cancelWork() }()
	m.Status = "running"
	start = time.Now()
	m.StartedUTC = start.UTC()
	if err = checkResources(children, start, &m); err != nil {
		return m, err
	}
	position := 0
	for _, size := range RequestSizes(o.Images) {
		if !ownsListener(api.cmd.Process.Pid, port) {
			m.Issues = append(m.Issues, "api_listener_ownership_lost")
			return m, errors.New("api_listener_ownership_lost")
		}
		groupFixtures := fixtures[position : position+size]
		submission := Submission{StartedMS: float64(time.Since(start)) / float64(time.Millisecond), Outcome: "uncertain"}
		for _, f := range groupFixtures {
			submission.Names = append(submission.Names, f.Name)
		}
		response, uploadErr := upload(workCtx, client, base, fixtureDir, m.RunID, groupFixtures)
		submission.FinishedMS = float64(time.Since(start)) / float64(time.Millisecond)
		if uploadErr == nil {
			mapped, mapErr := MapBatch(m.RunID, groupFixtures, response, m.Jobs)
			uploadErr = mapErr
			if mapErr == nil {
				m.Jobs = append(m.Jobs, mapped...)
				submission.BatchID = response.ID
				submission.Outcome = "accepted"
				for _, j := range mapped {
					submission.JobIDs = append(submission.JobIDs, j.ID)
				}
			}
		}
		m.Submissions = append(m.Submissions, submission)
		if uploadErr != nil {
			m.Issues = append(m.Issues, "submission_failed_or_uncertain")
			return m, uploadErr
		}
		position += size
		m.ElapsedMS = float64(time.Since(start)) / float64(time.Millisecond)
		if err = jsonFile(dir, "run-manifest.json", m); err != nil {
			return m, err
		}
		if err = checkResources(children, start, &m); err != nil {
			return m, err
		}
	}
	finished := float64(time.Since(start)) / float64(time.Millisecond)
	m.SubmissionFinishedMS = &finished
	for {
		jobs, attempts, e := snapshot(workCtx, conn, m.RunID, fixtures)
		if e != nil {
			return m, e
		}
		m.Jobs, m.Attempts = jobs, attempts
		if len(m.Jobs) != m.Images {
			return m, errors.New("database_job_mapping_incomplete")
		}
		if err = checkResources(children, start, &m); err != nil {
			return m, err
		}
		terminal := 0
		failed := 0
		for _, j := range m.Jobs {
			if j.Status == "succeeded" || j.Status == "failed" {
				terminal++
			}
			if j.Status == "failed" {
				failed++
			}
		}
		if terminal == m.Images {
			elapsed := float64(time.Since(start)) / float64(time.Millisecond)
			m.ElapsedMS = elapsed
			m.TerminalObservedMS = &elapsed
			w, e := observeWorkers(workCtx, b, children, tags)
			m.WorkerEvidence = append(m.WorkerEvidence, w)
			if e != nil || !w.Verified {
				m.Issues = append(m.Issues, "final_worker_count_unverified")
				return m, errors.New("final_worker_count_unverified")
			}
			if err = validateOutputs(workCtx, client, base, storage, &m, fixtures); err != nil {
				m.Issues = append(m.Issues, "input_or_output_integrity_failed")
				return m, err
			}
			m.Status = "completed"
			if failed > 0 {
				m.Status = "completed_with_failures"
			}
			return m, nil
		}
		w, e := observeWorkers(workCtx, b, children, tags)
		m.WorkerEvidence = append(m.WorkerEvidence, w)
		if e != nil || !w.Verified {
			m.Issues = append(m.Issues, "worker_count_changed_or_unavailable")
			return m, errors.New("worker_count_changed_or_unavailable")
		}
		m.ElapsedMS = float64(time.Since(start)) / float64(time.Millisecond)
		if err = jsonFile(dir, "run-manifest.json", m); err != nil {
			return m, err
		}
		if err = pause(workCtx, 500*time.Millisecond); err != nil {
			return m, err
		}
	}
}

// Execute defaults to local, offline checks. The only path to sockets, engine
// builds and application children is an explicit --run flag.
func Execute(ctx context.Context, args []string, out io.Writer) error {
	o, err := Parse(args)
	if err != nil {
		return err
	}
	if err = resolveOptions(&o); err != nil {
		return err
	}
	for _, e := range os.Environ() {
		name, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(strings.ToUpper(name), "PG") {
			return errors.New("unset inherited PG* connection overrides before benchmark preflight")
		}
	}
	identityCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	revision, dirty, digest, err := sourceIdentity(identityCtx, o.Repo)
	cancel()
	if err != nil {
		return err
	}
	targets, err := LoadTargets(o.EnvFile)
	if err != nil {
		return err
	}
	env, err := machineEnvironment(os.TempDir())
	if err != nil {
		return err
	}
	if err = ResourcePreflight(env); err != nil {
		return err
	}
	env.EngineCommit = EngineCommit
	env.HarnessRevision = revision
	env.Config = map[string]any{"gomaxprocs_per_application": 1, "worker_prefetch": 1, "lease": "30s", "heartbeat": "5s", "retry_base": "1s", "retry_max": "4s", "max_attempts": 3, "recovery_poll": "500ms", "dispatcher_poll": "500ms", "confirm_timeout": "5s", "poll_interval": "500ms plus sequential requests", "minimum_free_memory_bytes": minimumFreeMemory, "minimum_free_disk_bytes": minimumFreeDisk, "maximum_owned_working_set_bytes": maximumOwnedWorkingSet, "namespace": Namespace, "storage": "fresh temporary root per experiment", "http_binding": "unchanged release engine binds all interfaces on a temporary port"}
	if !o.Run {
		return json.NewEncoder(out).Encode(map[string]any{"mode": "offline_preflight", "engine_commit": EngineCommit, "harness_revision": revision, "harness_dirty": dirty, "harness_source_sha256": digest, "request_sizes": RequestSizes(o.Images), "workers": o.Workers, "repeat": o.Repeat, "resource_preflight": "passed", "live_checks": "not performed; provisioning, permissions, schema, topology, idle state and worker identity remain unverified", "workload_executed": false})
	}
	release, err := exclusiveRun()
	if err != nil {
		return err
	}
	defer release()
	if err = executionBusy(); err != nil {
		return err
	}
	session, err := os.MkdirTemp("", "cloudforge-bench-session-")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Evidence session:", session, "(publish results/ only; private/ contains credentials)")
	for _, name := range []string{"private", "results", "storage"} {
		if err = os.Mkdir(filepath.Join(session, name), 0700); err != nil {
			return err
		}
	}
	journal := map[string]any{"status": "preflight", "engine_commit": EngineCommit, "workload_started": false}
	defer func() { _ = jsonFile(session, "session.json", journal) }()
	preCtx, preCancel := context.WithTimeout(ctx, 10*time.Second)
	conn, pgVersion, err := connectObserver(preCtx, targets)
	preCancel()
	if err != nil {
		journal["status"] = "blocked_database_preflight"
		return err
	}
	defer conn.Close(context.Background())
	env.PostgreSQLVersion = pgVersion
	broker := newBroker(targets)
	defer broker.client.CloseIdleConnections()
	preCtx, preCancel = context.WithTimeout(ctx, 10*time.Second)
	rabbitVersion, err := broker.preflight(preCtx)
	preCancel()
	if err != nil {
		journal["status"] = "blocked_broker_preflight"
		return err
	}
	env.RabbitMQVersion = rabbitVersion
	bin, hashes, goVersion, err := prepareEngine(ctx, o.Repo, session)
	if err != nil {
		journal["status"] = "blocked_engine_build"
		return err
	}
	env.GoVersion = goVersion
	base := Manifest{Schema: 1, EngineCommit: EngineCommit, HarnessRevision: revision, HarnessDirty: dirty, HarnessSHA256: digest}
	for repetition := 0; repetition < o.Repeat; repetition++ {
		if err = ResourcePreflightFromHost(); err != nil {
			journal["status"] = "blocked_resource_preflight"
			return err
		}
		// Recheck emptiness before each repetition; previous records are retained.
		preCtx, preCancel = context.WithTimeout(ctx, 10*time.Second)
		if repetition == 0 {
			_, err = broker.preflight(preCtx)
		} else {
			// Management counters can lag after this harness stops its children.
			// Wait only for read-only idle verification; never purge or mutate.
			for {
				_, err = broker.preflight(preCtx)
				if err == nil {
					break
				}
				if pause(preCtx, 500*time.Millisecond) != nil {
					break
				}
			}
		}
		if err == nil {
			err = databaseIdle(preCtx, conn)
		}
		preCancel()
		if err != nil {
			journal["status"] = "blocked_repeat_preflight"
			return err
		}
		journal["workload_started"] = true
		m, runErr := runExperiment(ctx, o, targets, session, bin, base, env, hashes, conn, broker)
		fmt.Fprintln(out, "Run", m.RunID, "status:", m.Status, "scaling valid:", Summarize(m).ScalingValid)
		if runErr != nil || m.Status != "completed" {
			journal["status"] = "stopped_after_non_success"
			if runErr != nil {
				return runErr
			}
			return errors.New("experiment completed with failures; evidence retained")
		}
	}
	journal["status"] = "completed"
	return nil
}

func ResourcePreflightFromHost() error {
	env, err := machineEnvironment(os.TempDir())
	if err != nil {
		return err
	}
	return ResourcePreflight(env)
}
