package benchmark

import "time"

type Fixture struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type Job struct {
	ID             string     `json:"id"`
	BatchID        string     `json:"batch_id"`
	InputID        string     `json:"input_id"`
	Fixture        string     `json:"fixture"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempt_count"`
	Worker         *string    `json:"claimed_by"`
	Created        time.Time  `json:"created_at"`
	Started        *time.Time `json:"started_at"`
	Completed      *time.Time `json:"completed_at"`
	ErrorCode      *string    `json:"error_code"`
	OutputVerified bool       `json:"output_verified"`
	AttemptID      *string    `json:"attempt_id"`
	Output         *Output    `json:"output"`
}

type Output struct {
	ID        string `json:"output_id"`
	AttemptID string `json:"attempt_id"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Format    string `json:"format"`
	Bytes     int64  `json:"bytes"`
}

type Attempt struct {
	ID            string     `json:"attempt_id"`
	JobID         string     `json:"job_id"`
	Number        int        `json:"attempt_number"`
	Worker        string     `json:"worker_id"`
	Outcome       string     `json:"outcome"`
	Started       time.Time  `json:"started_at"`
	Completed     *time.Time `json:"completed_at"`
	ErrorCode     *string    `json:"error_code"`
	RetryDecision *string    `json:"retry_decision"`
}

type ResourceSample struct {
	UTC                   time.Time `json:"utc"`
	ElapsedMS             float64   `json:"elapsed_ms"`
	Service               string    `json:"service"`
	PID                   int       `json:"pid"`
	CPUSeconds            float64   `json:"cpu_seconds"`
	WorkingSetBytes       uint64    `json:"working_set_bytes"`
	OSPeakWorkingSetBytes uint64    `json:"os_peak_working_set_bytes"`
}

type ResourceSummary struct {
	Service         string   `json:"service"`
	PID             int      `json:"pid"`
	Samples         int      `json:"samples"`
	CPUSeconds      *float64 `json:"observed_cpu_seconds"`
	SampledMaxBytes uint64   `json:"sampled_max_working_set_bytes"`
	OSPeakBytes     uint64   `json:"os_peak_working_set_bytes"`
}

type Submission struct {
	Names      []string `json:"fixture_names"`
	BatchID    string   `json:"batch_id,omitempty"`
	JobIDs     []string `json:"job_ids"`
	StartedMS  float64  `json:"started_ms"`
	FinishedMS float64  `json:"finished_ms"`
	Outcome    string   `json:"outcome"`
}

type WorkerEvidence struct {
	UTC                 time.Time       `json:"utc"`
	ExpectedTags        []string        `json:"expected_tags"`
	ObservedTags        []string        `json:"observed_tags"`
	OwnedProcessesAlive bool            `json:"owned_processes_alive"`
	Verified            bool            `json:"verified"`
	Processes           []WorkerProcess `json:"owned_workers"`
}

type WorkerProcess struct {
	WorkerID string `json:"worker_id"`
	PID      int    `json:"pid"`
	Alive    bool   `json:"alive"`
}

type CleanupEvidence struct {
	OwnedProcesses int  `json:"owned_processes"`
	AllExited      bool `json:"all_exited"`
	Forced         bool `json:"forced_termination_needed"`
}

type Manifest struct {
	Schema               int               `json:"schema_version"`
	RunID                string            `json:"run_id"`
	EngineCommit         string            `json:"engine_commit"`
	HarnessRevision      string            `json:"harness_revision"`
	HarnessDirty         bool              `json:"harness_dirty"`
	HarnessSHA256        string            `json:"harness_source_sha256"`
	Profile              string            `json:"profile"`
	Kind                 string            `json:"kind"`
	Images               int               `json:"expected_images"`
	Workers              int               `json:"requested_workers"`
	StartedUTC           time.Time         `json:"started_utc"`
	EndedUTC             *time.Time        `json:"ended_utc"`
	ElapsedMS            float64           `json:"elapsed_ms"`
	SubmissionFinishedMS *float64          `json:"submission_finished_ms"`
	TerminalObservedMS   *float64          `json:"all_terminal_observed_ms"`
	Status               string            `json:"status"`
	Issues               []string          `json:"issues"`
	Submissions          []Submission      `json:"submissions"`
	WorkerEvidence       []WorkerEvidence  `json:"worker_evidence"`
	Jobs                 []Job             `json:"jobs"`
	Attempts             []Attempt         `json:"attempts"`
	Resources            []ResourceSample  `json:"resource_samples"`
	BinarySHA256         map[string]string `json:"engine_binary_sha256"`
	Cleanup              CleanupEvidence   `json:"cleanup"`
}

type Distribution struct {
	N        int      `json:"n"`
	MedianMS *float64 `json:"median_ms"`
	P95MS    *float64 `json:"p95_ms"`
}

type Summary struct {
	RunID                    string            `json:"run_id"`
	Status                   string            `json:"status"`
	Expected                 int               `json:"expected"`
	Mapped                   int               `json:"mapped"`
	Succeeded                int               `json:"succeeded"`
	Failed                   int               `json:"failed"`
	Pending                  int               `json:"pending"`
	Missing                  int               `json:"missing"`
	RetriedJobs              int               `json:"retried_jobs"`
	WindowMS                 float64           `json:"window_ms"`
	SuccessfulJobsPerSecond  *float64          `json:"successful_jobs_per_second"`
	CompletionMS             *float64          `json:"batch_completion_ms"`
	JobLatency               Distribution      `json:"job_latency"`
	AttemptDuration          Distribution      `json:"attempt_duration"`
	MissingJobTimestamps     int               `json:"missing_or_invalid_terminal_job_timestamps"`
	MissingAttemptTimestamps int               `json:"missing_or_invalid_terminal_attempt_timestamps"`
	ScalingValid             bool              `json:"valid_for_worker_scaling"`
	Resources                []ResourceSummary `json:"process_resources"`
	Limitations              []string          `json:"limitations"`
}

type Environment struct {
	EngineCommit         string         `json:"engine_commit"`
	HarnessRevision      string         `json:"harness_revision"`
	OS                   string         `json:"os"`
	Architecture         string         `json:"architecture"`
	OSVersion            string         `json:"os_version"`
	CPUModel             string         `json:"cpu_model"`
	LogicalCPUs          int            `json:"logical_cpus"`
	TotalMemoryBytes     uint64         `json:"total_memory_bytes"`
	AvailableMemoryBytes uint64         `json:"available_memory_bytes"`
	FreeDiskBytes        uint64         `json:"free_disk_bytes"`
	GoVersion            string         `json:"engine_go_version"`
	PostgreSQLVersion    string         `json:"postgresql_version,omitempty"`
	RabbitMQVersion      string         `json:"rabbitmq_version,omitempty"`
	Config               map[string]any `json:"non_secret_configuration"`
}
