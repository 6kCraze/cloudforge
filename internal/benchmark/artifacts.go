package benchmark

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func jsonFile(dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// Only harness-created, fixed artifact names are used. No directory removal.
	return replaceArtifact(dir, name, append(b, '\n'))
}

func replaceArtifact(dir, name string, data []byte) error {
	path := filepath.Join(dir, "."+name+".next")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(path, filepath.Join(dir, name))
}

func csvFile(dir, name string, header []string, rows [][]string) error {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	err := w.Write(header)
	if err == nil {
		err = w.WriteAll(rows)
	}
	w.Flush()
	if err == nil {
		err = w.Error()
	}
	if err != nil {
		return err
	}
	return replaceArtifact(dir, name, b.Bytes())
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func optionalStamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return stamp(*t)
}
func optionalString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func decimal(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func outputCells(o *Output) []string {
	if o == nil {
		return []string{"", "", "", "", "", ""}
	}
	return []string{o.ID, o.AttemptID, strconv.Itoa(o.Width), strconv.Itoa(o.Height), o.Format, strconv.FormatInt(o.Bytes, 10)}
}

// Export uses the manifest as the single source for CSV rows and calculations.
// A running checkpoint remains distinguishable if the parent is interrupted.
func Export(dir string, m Manifest, env Environment, fixtures []Fixture) error {
	for _, entry := range []struct {
		name string
		v    any
	}{{"run-manifest.json", m}, {"environment.json", env}, {"fixtures.json", fixtures}, {"summary.json", Summarize(m)}} {
		if err := jsonFile(dir, entry.name, entry.v); err != nil {
			return err
		}
	}
	var rows [][]string
	for _, j := range m.Jobs {
		row := []string{j.ID, j.BatchID, j.InputID, j.Fixture, j.Status, strconv.Itoa(j.Attempts), optionalString(j.Worker), stamp(j.Created), optionalStamp(j.Started), optionalStamp(j.Completed), optionalString(j.ErrorCode), strconv.FormatBool(j.OutputVerified), optionalString(j.AttemptID)}
		rows = append(rows, append(row, outputCells(j.Output)...))
	}
	if err := csvFile(dir, "jobs.csv", []string{"job_id", "batch_id", "input_id", "fixture", "status", "attempt_count", "worker_id", "created_at", "started_at", "completed_at", "error_code", "output_verified", "attempt_id", "output_id", "output_attempt_id", "output_width", "output_height", "output_format", "output_bytes"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, a := range m.Attempts {
		rows = append(rows, []string{a.ID, a.JobID, strconv.Itoa(a.Number), a.Worker, a.Outcome, stamp(a.Started), optionalStamp(a.Completed), optionalString(a.ErrorCode), optionalString(a.RetryDecision)})
	}
	if err := csvFile(dir, "attempts.csv", []string{"attempt_id", "job_id", "attempt_number", "worker_id", "outcome", "started_at", "completed_at", "error_code", "retry_decision"}, rows); err != nil {
		return err
	}
	rows = nil
	for _, s := range m.Resources {
		rows = append(rows, []string{stamp(s.UTC), decimal(s.ElapsedMS), s.Service, strconv.Itoa(s.PID), decimal(s.CPUSeconds), fmt.Sprint(s.WorkingSetBytes), fmt.Sprint(s.OSPeakWorkingSetBytes)})
	}
	return csvFile(dir, "resources.csv", []string{"utc", "elapsed_ms", "service", "pid", "cpu_seconds", "working_set_bytes", "os_peak_working_set_bytes"}, rows)
}
