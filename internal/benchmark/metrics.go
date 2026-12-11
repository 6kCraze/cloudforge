package benchmark

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"
)

func durationMS(start time.Time, end *time.Time) (float64, bool) {
	if start.IsZero() || end == nil || end.IsZero() || end.Before(start) {
		return 0, false
	}
	return float64(end.Sub(start)) / float64(time.Millisecond), true
}

func distribution(values []float64) Distribution {
	d := Distribution{N: len(values)}
	if len(values) == 0 {
		return d
	}
	v := append([]float64(nil), values...)
	sort.Float64s(v)
	median := v[len(v)/2]
	if len(v)%2 == 0 {
		median = (v[len(v)/2-1] + median) / 2
	}
	p95 := v[int(math.Ceil(.95*float64(len(v))))-1]
	d.MedianMS = &median
	d.P95MS = &p95
	return d
}

func Classify(ctxErr error, expected, mapped, terminal int, otherFailure bool) string {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return "timed_out"
	}
	if ctxErr != nil {
		return "cancelled"
	}
	if otherFailure {
		return "failed"
	}
	if mapped != expected || terminal != expected {
		return "partial"
	}
	return "completed"
}

func Summarize(m Manifest) Summary {
	s := Summary{RunID: m.RunID, Status: m.Status, Expected: m.Images, Mapped: len(m.Jobs), WindowMS: m.ElapsedMS, CompletionMS: m.TerminalObservedMS}
	s.Missing = max(0, m.Images-len(m.Jobs))
	var latency, attempts []float64
	for _, j := range m.Jobs {
		if j.Attempts > 1 {
			s.RetriedJobs++
		}
		if j.Status == "succeeded" {
			s.Succeeded++
		} else if j.Status == "failed" {
			s.Failed++
		} else {
			s.Pending++
		}
		if j.Status == "succeeded" || j.Status == "failed" {
			if d, ok := durationMS(j.Created, j.Completed); ok {
				latency = append(latency, d)
			} else {
				s.MissingJobTimestamps++
			}
		}
	}
	for _, a := range m.Attempts {
		if a.Outcome != "running" {
			if d, ok := durationMS(a.Started, a.Completed); ok {
				attempts = append(attempts, d)
			} else {
				s.MissingAttemptTimestamps++
			}
		}
	}
	s.JobLatency = distribution(latency)
	s.AttemptDuration = distribution(attempts)
	if m.ElapsedMS > 0 {
		rate := float64(s.Succeeded) / (m.ElapsedMS / 1000)
		s.SuccessfulJobsPerSecond = &rate
	}
	s.ScalingValid = m.Kind == "benchmark" && m.Status == "completed" && m.ElapsedMS > 0 && m.TerminalObservedMS != nil && *m.TerminalObservedMS > 0 && m.Cleanup.AllExited && len(m.WorkerEvidence) >= 2 && len(m.Issues) == 0 && s.Succeeded == m.Images && s.Failed == 0 && s.MissingJobTimestamps == 0 && s.MissingAttemptTimestamps == 0
	counts := map[string]int{}
	for _, a := range m.Attempts {
		counts[a.JobID]++
	}
	for _, j := range m.Jobs {
		if j.Attempts < 1 || counts[j.ID] != j.Attempts {
			s.ScalingValid = false
		}
	}
	for _, w := range m.WorkerEvidence {
		if !w.Verified || len(w.ExpectedTags) != m.Workers || len(w.ObservedTags) != m.Workers || len(w.Processes) != m.Workers {
			s.ScalingValid = false
		}
		for _, p := range w.Processes {
			if !p.Alive || p.PID <= 0 {
				s.ScalingValid = false
			}
		}
	}
	for _, j := range m.Jobs {
		if j.Status == "succeeded" && !j.OutputVerified {
			s.ScalingValid = false
		}
	}
	s.Resources = AggregateResources(m.Resources)
	s.Limitations = []string{"Median averages the two middle observations; p95 is nearest rank ceil(0.95*n). Small sample tails are unstable.", "Job latency includes queueing and retries; attempt duration is not pure CPU time.", "Window starts immediately before first upload and ends at terminal observation or abort; partial/failed/timed-out evidence is retained.", "Resource CPU is the difference between first/last cumulative process samples; startup and post-observation CPU can be missed.", "Sampled memory maxima and OS process-lifetime peak working sets differ. No container, WSL, GPU or total-system consumption is measured.", "One local API, dispatcher and shared broker/disk can limit scaling; this is not a worker-only throughput benchmark."}
	return s
}

func AggregateResources(samples []ResourceSample) []ResourceSummary {
	groups := map[int][]ResourceSample{}
	for _, s := range samples {
		groups[s.PID] = append(groups[s.PID], s)
	}
	var result []ResourceSummary
	for pid, v := range groups {
		sort.SliceStable(v, func(i, j int) bool { return v[i].ElapsedMS < v[j].ElapsedMS })
		r := ResourceSummary{PID: pid, Service: v[0].Service, Samples: len(v)}
		for _, s := range v {
			r.SampledMaxBytes = max(r.SampledMaxBytes, s.WorkingSetBytes)
			r.OSPeakBytes = max(r.OSPeakBytes, s.OSPeakWorkingSetBytes)
		}
		if len(v) >= 2 && v[len(v)-1].CPUSeconds >= v[0].CPUSeconds {
			cpu := v[len(v)-1].CPUSeconds - v[0].CPUSeconds
			r.CPUSeconds = &cpu
		}
		result = append(result, r)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PID < result[j].PID })
	return result
}
