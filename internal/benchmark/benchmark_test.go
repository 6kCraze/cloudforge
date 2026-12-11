package benchmark

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCLIOptInAndBounds(t *testing.T) {
	o, err := Parse(nil)
	if err != nil || o.Run || o.Images != 10 || o.Workers != 1 || o.Repeat != 1 {
		t.Fatal("unsafe default", o, err)
	}
	for _, args := range [][]string{{"--workers", "3"}, {"--images", "100"}, {"--images", "2"}, {"--repeat", "0"}, {"--repeat", "4"}, {"--timeout", "0s"}, {"--timeout", "6m"}, {"--profile", "other"}, {"--run", "unexpected"}, {"--smoke", "--images", "2", "--workers", "2"}, {"--unknown"}} {
		if _, err := Parse(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	o, err = Parse([]string{"--smoke", "--images", "2", "--run"})
	if err != nil || !o.Run || !o.Smoke {
		t.Fatal(o, err)
	}
	o, err = Parse([]string{"--images", "25", "--workers", "2", "--repeat", "3"})
	if err != nil || o.Run {
		t.Fatal(o, err)
	}
}

func safeTargets() Targets {
	return Targets{"postgres://cloudforge_benchmark:unit_test_password_1234@127.0.0.1:5432/cloudforge_benchmark?sslmode=disable", "amqp://cloudforge_benchmark:another_test_password_1234@127.0.0.1:5672/cloudforge_benchmark", "http://127.0.0.1:15672"}
}

func TestStrictTargets(t *testing.T) {
	t.Setenv("PGAPPNAME", "")
	t.Setenv("PGOPTIONS", "")
	t.Setenv("PGSERVICE", "")
	good := safeTargets()
	if err := ValidateTargets(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(good.Database, "/cloudforge_benchmark?", "/cloudforge?", 1),
		strings.Replace(good.Database, "cloudforge_benchmark:", "cloudforge_test:", 1),
		strings.Replace(good.Database, "/cloudforge_benchmark?", "/cloudforge_test?", 1),
		strings.Replace(good.Database, "127.0.0.1", "example.com", 1),
		good.Database + "&host=localhost", good.Database + "&user=cloudforge", good.Database + "&options=-crole=cloudforge",
		good.Database + "#ignored", strings.Replace(good.Database, ":5432", ":99999", 1),
		strings.Replace(good.Database, "unit_test_password_1234", "short", 1),
		strings.Replace(good.Database, "unit_test_password_1234", "REPLACE_WITH_A_PASSWORD", 1),
	} {
		v := good
		v.Database = bad
		if err := ValidateTargets(v); err == nil {
			t.Errorf("accepted unsafe database: %s", bad)
		}
	}
	for _, bad := range []string{strings.Replace(good.Broker, "/cloudforge_benchmark", "/", 1), strings.Replace(good.Broker, "cloudforge_benchmark:", "guest:", 1), good.Broker + "?vhost=cloudforge", strings.Replace(good.Broker, "127.0.0.1", "remote", 1)} {
		v := good
		v.Broker = bad
		if ValidateTargets(v) == nil {
			t.Error("unsafe broker accepted")
		}
	}
	for _, bad := range []string{"http://user:password@127.0.0.1:15672", "https://remote:15672", "http://127.0.0.1:15672/path", "http://127.0.0.1:15672?x=1"} {
		v := good
		v.Management = bad
		if ValidateTargets(v) == nil {
			t.Error("unsafe management accepted")
		}
	}
	t.Setenv("PGOPTIONS", "-c role=cloudforge")
	if ValidateTargets(good) == nil {
		t.Fatal("inherited role override accepted")
	}
}

func TestNoEnvironmentFallbackOrDuplicateKeys(t *testing.T) {
	t.Setenv("DATABASE_URL", safeTargets().Database)
	t.Setenv("TEST_DATABASE_URL", safeTargets().Database)
	if _, err := LoadTargets(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Fatal("fell back to inherited configuration")
	}
	for _, body := range []string{"BENCH_DATABASE_URL=\nBENCH_DATABASE_URL=other", "DATABASE_URL=secret", "BENCH_DATABASE_URL=foo\nUNKNOWN=x"} {
		path := filepath.Join(t.TempDir(), "bad.env")
		_ = os.WriteFile(path, []byte(body), 0600)
		if _, err := LoadTargets(path); err == nil {
			t.Fatal("bad config accepted")
		}
	}
}

func TestRequestManifestGrouping(t *testing.T) {
	for _, c := range []struct {
		n    int
		want []int
	}{{2, []int{2}}, {10, []int{4, 4, 2}}, {25, []int{4, 4, 4, 4, 4, 4, 1}}} {
		if !reflect.DeepEqual(RequestSizes(c.n), c.want) {
			t.Fatal(c)
		}
	}
}

func TestDeterministicFixturesAndValidation(t *testing.T) {
	a, err := GenerateFixtures(filepath.Join(t.TempDir(), "a"), 2)
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateFixtures(filepath.Join(t.TempDir(), "b"), 2)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("fixtures changed", err)
	}
	if a[0].Format != "png" || a[1].Format != "jpeg" || a[0].SHA256 == a[1].SHA256 {
		t.Fatal(a)
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "bad.png"), []byte("not an image"), 0600)
	for _, name := range []string{"bad.png", "../outside.png"} {
		if _, err := InspectFixture(dir, name); err == nil {
			t.Fatal("invalid fixture accepted")
		}
	}
}

const testRun = "70ce5d5f-e276-4e0b-b87c-1836caf30f1a"

func responseFixture() ([]Fixture, BatchResponse) {
	f := []Fixture{{Name: "a.png", Format: "png", Bytes: 50, Width: 10, Height: 8}}
	var b BatchResponse
	_ = json.Unmarshal([]byte(`{"id":"aed669fb-9ab1-40be-8314-83abdef9effa","job_count":1,"jobs":[{"id":"7b9fc074-9d54-4b72-a26d-cc8634834001","input_id":"51730c28-4352-4e73-9382-9168e9c4c205","original_name":"`+testRun+`-a.png","type":"image.thumbnail","status":"queued","format":"png","bytes":50,"width":10,"height":8}]}`), &b)
	return f, b
}

func TestUniqueInputJobMapping(t *testing.T) {
	f, b := responseFixture()
	mapped, err := MapBatch(testRun, f, b, nil)
	if err != nil || len(mapped) != 1 || mapped[0].Fixture != "a.png" {
		t.Fatal(mapped, err)
	}
	if _, err = MapBatch(testRun, f, b, mapped); err == nil {
		t.Fatal("duplicate delivery mapped as a new input")
	}
	for _, mutate := range []func(*BatchResponse){func(b *BatchResponse) { b.Count = 2 }, func(b *BatchResponse) { b.Jobs[0].Name = "unknown" }, func(b *BatchResponse) { b.Jobs[0].Bytes++ }, func(b *BatchResponse) { b.Jobs[0].ID = "bad" }, func(b *BatchResponse) { b.Jobs[0].Type = "synthetic.sha256" }} {
		_, bad := responseFixture()
		mutate(&bad)
		if _, err = MapBatch(testRun, f, bad, nil); err == nil {
			t.Fatal("mapping mismatch accepted")
		}
	}
}

func TestMetricsMissingTimesAndPartialEvidence(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Second)
	before := start.Add(-time.Second)
	m := Manifest{RunID: testRun, Images: 4, Kind: "benchmark", Status: "timed_out", ElapsedMS: 4000, Jobs: []Job{
		{ID: "a", Status: "succeeded", Created: start, Completed: &end, Attempts: 2},
		{ID: "b", Status: "failed", Created: start, Completed: nil},
		{ID: "c", Status: "running", Created: start},
	}, Attempts: []Attempt{{Outcome: "succeeded", Started: start, Completed: &end}, {Outcome: "expired", Started: start, Completed: &before}, {Outcome: "running", Started: start}}}
	s := Summarize(m)
	if s.SuccessfulJobsPerSecond == nil || *s.SuccessfulJobsPerSecond != .25 || s.Failed != 1 || s.Pending != 1 || s.Missing != 1 || s.RetriedJobs != 1 || s.CompletionMS != nil || s.ScalingValid {
		t.Fatal(s)
	}
	if s.JobLatency.N != 1 || *s.JobLatency.MedianMS != 2000 || s.MissingJobTimestamps != 1 || s.MissingAttemptTimestamps != 1 {
		t.Fatal(s)
	}
	if Summarize(Manifest{}).SuccessfulJobsPerSecond != nil {
		t.Fatal("invented a zero-window rate")
	}
}

func TestMedianAndNearestRankP95(t *testing.T) {
	for _, c := range []struct {
		v           []float64
		median, p95 float64
	}{{[]float64{9, 1, 5}, 5, 9}, {[]float64{4, 1, 3, 2}, 2.5, 4}, {[]float64{7}, 7, 7}} {
		d := distribution(c.v)
		if d.N != len(c.v) || *d.MedianMS != c.median || *d.P95MS != c.p95 {
			t.Fatal(d)
		}
	}
	if distribution(nil).MedianMS != nil {
		t.Fatal("empty distribution fabricated")
	}
	var v []float64
	for i := 1; i <= 20; i++ {
		v = append(v, float64(i))
	}
	if *distribution(v).P95MS != 19 {
		t.Fatal("wrong rank")
	}
}

func TestTimeoutClassification(t *testing.T) {
	for _, c := range []struct {
		err              error
		mapped, terminal int
		failure          bool
		want             string
	}{{context.DeadlineExceeded, 1, 0, false, "timed_out"}, {context.Canceled, 1, 0, false, "cancelled"}, {nil, 2, 2, false, "completed"}, {nil, 1, 1, false, "partial"}, {nil, 2, 2, true, "failed"}} {
		if got := Classify(c.err, 2, c.mapped, c.terminal, c.failure); got != c.want {
			t.Fatal(got, c.want)
		}
	}
}

func TestResourceAggregationDoesNotInventPeaksOrCPU(t *testing.T) {
	r := AggregateResources([]ResourceSample{{PID: 1, ElapsedMS: 100, CPUSeconds: 3, WorkingSetBytes: 20, OSPeakWorkingSetBytes: 80}, {PID: 1, ElapsedMS: 0, CPUSeconds: 1, WorkingSetBytes: 50, OSPeakWorkingSetBytes: 70}, {PID: 2, CPUSeconds: 10, WorkingSetBytes: 2, OSPeakWorkingSetBytes: 3}})
	if len(r) != 2 || *r[0].CPUSeconds != 2 || r[0].SampledMaxBytes != 50 || r[0].OSPeakBytes != 80 || r[1].CPUSeconds != nil {
		t.Fatal(r)
	}
}

func TestCSVJSONConsistencyAndRecomputation(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Second)
	m := Manifest{Schema: 1, RunID: testRun, Images: 2, Status: "partial", ElapsedMS: 2000, Jobs: []Job{{ID: "job", Fixture: "a.png", Status: "succeeded", Created: start, Completed: &end}}, Attempts: []Attempt{{ID: "attempt", JobID: "job", Outcome: "succeeded", Started: start, Completed: &end}}, Resources: []ResourceSample{{PID: 1, ElapsedMS: 0, CPUSeconds: 1}, {PID: 1, ElapsedMS: 2000, CPUSeconds: 1.5}}}
	if err := Export(dir, m, Environment{OS: "windows"}, []Fixture{{Name: "a.png"}}); err != nil {
		t.Fatal(err)
	}
	var restored Manifest
	data, _ := os.ReadFile(filepath.Join(dir, "run-manifest.json"))
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "summary.json"))
	var summary Summary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Summarize(restored), summary) {
		t.Fatal("summary cannot be reproduced from raw manifest")
	}
	// Repeated checkpoints replace only owned artifacts and remain decodable.
	if err := Export(dir, m, Environment{OS: "windows"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jobs.csv", "attempts.csv"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		_ = f.Close()
		if err != nil || len(rows) != 2 || rows[1][0] == "" {
			t.Fatal(name, rows, err)
		}
	}
	f, _ := os.Open(filepath.Join(dir, "resources.csv"))
	rows, err := csv.NewReader(f).ReadAll()
	_ = f.Close()
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
}

func TestResourcePreflightThresholds(t *testing.T) {
	if ResourcePreflight(Environment{AvailableMemoryBytes: minimumFreeMemory, FreeDiskBytes: minimumFreeDisk}) != nil {
		t.Fatal("valid budget rejected")
	}
	for _, e := range []Environment{{AvailableMemoryBytes: minimumFreeMemory - 1, FreeDiskBytes: minimumFreeDisk}, {AvailableMemoryBytes: minimumFreeMemory, FreeDiskBytes: minimumFreeDisk - 1}, {}} {
		if ResourcePreflight(e) == nil {
			t.Fatal("insufficient resources accepted")
		}
	}
}

func TestOutputExportKeepsMissingValuesBlank(t *testing.T) {
	if got := outputCells(nil); !reflect.DeepEqual(got, []string{"", "", "", "", "", ""}) {
		t.Fatal(got)
	}
	o := &Output{ID: "output", AttemptID: "attempt", Width: 320, Height: 240, Format: "png", Bytes: 1234}
	if got := outputCells(o); !reflect.DeepEqual(got, []string{"output", "attempt", "320", "240", "png", "1234"}) {
		t.Fatal(got)
	}
}

func TestScalingValidityNeedsCompleteEvidence(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Second)
	elapsed := 1000.0
	w := VerifyWorkers([]string{"cloudforge-worker-bench-1"}, true, []consumer{expectedConsumer("cloudforge-worker-bench-1")})
	w.Processes = []WorkerProcess{{WorkerID: "bench-1", PID: 42, Alive: true}}
	m := Manifest{Kind: "benchmark", Images: 1, Workers: 1, Status: "completed", ElapsedMS: elapsed, TerminalObservedMS: &elapsed, Cleanup: CleanupEvidence{AllExited: true}, WorkerEvidence: []WorkerEvidence{w, w}, Jobs: []Job{{ID: "j", Status: "succeeded", Created: start, Completed: &end, Attempts: 1, OutputVerified: true}}, Attempts: []Attempt{{JobID: "j", Started: start, Completed: &end, Outcome: "succeeded"}}}
	if !Summarize(m).ScalingValid {
		t.Fatal("complete fixture evidence rejected")
	}
	for _, change := range []func(*Manifest){func(v *Manifest) { v.Kind = "smoke" }, func(v *Manifest) { v.Attempts = nil }, func(v *Manifest) { v.ElapsedMS = 0 }, func(v *Manifest) { v.Cleanup.AllExited = false }, func(v *Manifest) { v.Workers = 2 }, func(v *Manifest) { v.Issues = []string{"uncertain_submission"} }} {
		bad := m
		change(&bad)
		if Summarize(bad).ScalingValid {
			t.Fatal("incomplete evidence accepted for scaling")
		}
	}
}
