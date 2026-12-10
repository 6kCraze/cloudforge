# Processing Studio: measured 10-image comparison

This is the first measured **current Studio** native-batch profile. It is separate from the [historical v0.6.0 baseline](benchmarks.md), whose engine, grouping and process topology differ. The [protocol](studio-measurement.md) was written before execution. All seven [raw JSON files and the recomputed summary](../benchmarks/studio-native-10/README.md) are retained; the [chart](images/studio-10-image-comparison.png) is generated from those files by `scripts/plot-studio-benchmark.ps1`.

![Successful jobs per second across three sequential runs with one and two workers](images/studio-10-image-comparison.png)

## Observed result

| Metric | One worker | Two workers |
| --- | ---: | ---: |
| Runs; succeeded jobs per run | 3; 10/10 each | 3; 10/10 each |
| Successful jobs/s, runs 1–3 | 37.04, 31.03, 31.42 | 39.61, 40.42, 39.39 |
| Median successful jobs/s | 31.42 | 39.61 |
| Throughput coefficient of variation | 8.3% | 1.1% |
| Median end-to-end batch time | 318.3 ms | 252.5 ms |
| Median of per-run median job latency | 79.7 ms | 36.9 ms |
| Median of per-run p95 job latency | 118.6 ms | 48.5 ms |
| Median of per-run median pre-claim wait | 60.2 ms | 17.1 ms |
| Median of per-run p95 pre-claim wait | 99.3 ms | 23.5 ms |
| Retried / failed jobs across all runs | 0 / 0 | 0 / 0 |

The observed median throughput ratio is **1.26×** (two workers / one worker). The predefined small comparison gate passed: three runs per configuration, clean committed source, 60/60 verified successes without retries, identical fixture/output hashes, at least a 1.2× median ratio, and coefficient of variation no greater than 15% within each configuration. Each two-worker run split work 5/5. The one-worker throughput range was 31.03–37.04 jobs/s; the two-worker range was 39.39–40.42 jobs/s. This is evidence for **this local 10-image workload**, not a production throughput, capacity ceiling or general scaling guarantee.

## What was measured

The tested code was commit [`be51475`](https://github.com/6kCraze/cloudforge/commit/be51475e4421c2a9becb62ece64b93820fda5920), with a clean worktree at execution. The fixed generated fixtures alternate PNG and JPEG and each encoded input SHA-256 is in the raw files. The runner executed all one-worker runs first, then all two-worker runs, sequentially. Each run created one native 10-item batch and verified stored input hashes, downloaded and fully decoded every winning PNG, compared output hashes across runs, observed 10 real RabbitMQ ACK calls, and checked persisted attempt counts and worker assignment.

The monotonic timer began immediately before the manifest POST and stopped at the first all-terminal item response. Sequential uploads, sealing, dispatch, queueing, processing and 50 ms status polling are included. Fixture generation, service startup, output-download verification and cleanup are excluded. PostgreSQL `started_at - created_at` is pre-claim wait; `completed_at - created_at` is job latency. The per-run p95 uses nearest rank over **10 jobs**, so it is the maximum job in that run. The table reports medians across the three per-run statistics; job observations within a run are correlated.

The machine had an Intel Core i7-10700, 17,083,887,616 bytes physical RAM and Windows `10.0.26300.0`; the run used Go `1.27.0`, PostgreSQL `17.11` and RabbitMQ `4.3.6`. The isolated `cloudforge_test` database and vhost were used. The API, dispatcher and workers shared one Go test process with `GOMAXPROCS=2`; process-specific CPU and memory cannot be separated here and are **unavailable**. The runner required at least 2 GiB available RAM and 1 GiB free disk before each run. Background apps, Windows scheduling and cache warming were not controlled. The fixed order may favor the later two-worker runs, and three repetitions remain a small sample.

## Reproduction and interpretation

Run `scripts/studio-benchmark.ps1` without `-Run` for a no-workload preflight, then use `-Run -Images 10 -Repeat 3` on an idle isolated test namespace. The [protocol](studio-measurement.md) lists exact safety and correctness checks. Recompute the committed summary with `py -3 scripts/summarize-studio-benchmark.py benchmarks/studio-native-10`; regenerate the chart with `scripts/plot-studio-benchmark.ps1`. The current report is a point-in-time comparison, and the raw per-run files should remain intact even if future runs are less favorable.

The likely reason for shorter persisted wait with two workers is competing consumption; that is an **inference**, not direct queue-residence telemetry. This experiment cannot isolate worker CPU time or attribute the entire batch difference to worker count. A counterbalanced repeated run and a separate-process Studio profile would be needed before making a stronger claim.
