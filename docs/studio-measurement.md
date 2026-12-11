# Current Studio measurement protocol

The current Processing Studio requires a **separate** measurement from the pinned [v0.6.0 historical baseline](benchmarks.md). This opt-in, lightweight comparison exercises a native logical thumbnail batch (10 or 25 images) through actual HTTP handlers, PostgreSQL, outbox dispatcher, RabbitMQ consumers and image workers. The API, dispatcher and workers run within one Go test process. Results are therefore **not directly comparable** with the older separate-process v0.6.0 measurements. Per-service CPU and memory cannot be reliably separated in this harness and are reported unavailable rather than estimated.

## Safe execution

Set up the isolated `cloudforge_test` database/vhost with `scripts/setup-test-infrastructure.ps1`. It must be at migration 11 and idle. Keep existing PostgreSQL and RabbitMQ containers running; stop the ordinary development API, dispatcher and workers. The runner never migrates, truncates, purges, downloads dependencies, or touches the development database. Its test fixture removes only its own records and temporary files after each run, after verifying the broker is idle.

```powershell
# From the repository root; preflight starts no workload.
.\scripts\studio-benchmark.ps1

# Opt in to three sequential 10-image runs with one worker, then three with two.
.\scripts\studio-benchmark.ps1 -Run -Images 10 -Repeat 3

# Recalculate from the path reported by the runner, without starting services.
py -3 .\scripts\summarize-studio-benchmark.py "<measurement-directory>"
```

The runner requires at least 2 GiB available RAM and 1 GiB free disk before starting and rechecks RAM before each run. It stops after any failed run and retains partial evidence. There are never more than two workers. Do not run it alongside integration suites or another benchmark. Outputs are written to a fresh local temporary directory, outside Git, and may contain local job IDs and machine specifications; review before publication.

## Definitions and acceptance gate

The fixed generated fixtures alternate PNG/JPEG, with encoded SHA-256 recorded in every result. The timer starts immediately before the native batch manifest POST and stops when the first all-terminal item response is observed. Sequential uploads, sealing, durable delivery, processing and 50 ms status polling are included; fixture generation, service startup, post-completion file downloads and cleanup are excluded. Throughput is succeeded jobs divided by this monotonic window. PostgreSQL `started_at - created_at` is pre-claim wait; `completed_at - created_at` is job latency. Per-job median and nearest-rank p95 are computed for each run. The summary reports the distribution of those per-run values and of batch time and throughput; job samples inside a run are correlated.

Every run must process all expected jobs with no retries or failures; verify every stored input SHA-256, download and fully decode every winning output, and compare output hashes across worker counts. The comparison gate is predefined: three runs per worker count, all outputs correct, same fixture hashes, clean committed source, two-worker median throughput at least 1.2 times one-worker, and throughput coefficient of variation at most 15% within each configuration. Passing this small gate supports a carefully scoped observation for **this** workload and machine. It does not prove production capacity or general linear scaling. A missed gate or overlapping run ranges is an inconclusive or unfavorable result to publish honestly.

The raw `manifest.json` records commit, source dirty state, Go/RabbitMQ versions when observable, machine CPU/RAM, worker counts and safety floors. Each run records PostgreSQL version, OS/architecture, fixture hashes, every job's persisted pre-claim wait, latency, attempt count, worker and output hash. Failed or timed-out runs keep their diagnostic output. The harness does not measure pure worker CPU time, broker queue residence, or separate process working sets. A future separate-process Studio profile would be required for those measurements.

The first completed [current Studio 10-image comparison](studio-10-image-comparison.md) retains all six runs, the recomputed summary and a chart. The historical v0.6.0 figures remain labeled separately.

## Separate fault measurement

`TestV5RealWorkerProcessCrashRecoversImage` is an opt-in integration check, not part of the throughput runner. Its `block` and `output_then_block` cases log the observed time from confirmed worker-process termination to the replacement attempt reaching `succeeded`, along with the attempt count and winning output SHA-256. The second case checks that the downloaded output is byte-for-byte identical to the replacement attempt's file while the crashed attempt's candidate remains separate. This short local fault experiment verifies a recovery path; its duration includes test polling and does not predict production recovery time. Keep its evidence separate from throughput results.
