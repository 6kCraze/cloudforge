# Checkpoint 1C: first measured ten-image baseline

Exactly one exploratory normal-workflow experiment ran on October 29, 2026: ten small images, one worker, one repetition. It passed. This is a local measurement of this dataset and configuration, not a production-capacity guarantee or evidence of worker scaling. No second repetition, two-worker comparison, 25-image experiment, queue-drain test or recovery workload ran.

## Exact invocation and provenance

```powershell
.\scripts\benchmark.ps1 -Profile v060-thumbnail -Images 10 -Workers 1 -Repeat 1 -TimeoutSeconds 120 -Run
```

- Run ID: `0679cc9e-73ce-4929-9454-8dee62b182f4`.
- Branch: `feature/processing-studio-benchmarks`. Harness Git HEAD: `ea0639e9e4dd281d5218784871ebe78b789dbfe4`; source was uncommitted.
- Executed harness-source SHA-256: `fab38eced99334ccf83343e67927f53a3cdcc80111afd3493666724f5291f30c`. An exact matching 19-file harness/module snapshot is retained outside Git.
- Engine: `v0.6.0` at `c28942c02eae650466799ed840db98ebae552af3`. All 69 extracted source blobs matched the release byte-for-byte; all three recorded binary hashes matched the executed binaries.
- UTC observation endpoints: `2026-10-29T21:14:55.6130711Z` to `2026-10-29T21:14:56.7175124Z`. The elapsed duration below comes from the monotonic clock, not subtraction of unrelated system clocks.
- Main, the annotated release tag, processing engine, migration history, APIs and UI were unchanged.

Three existing API requests submitted 4 + 4 + 2 files sequentially. They produced three independently committed server batches; the harness groups them into one experiment. They are not one atomic application transaction or a native logical batch.

Server batch IDs:

- `d08ee44d-9f6b-4357-8686-bad13cf18597`
- `5376dbd1-9340-4ad7-b7d5-0f9268f6ee3c`
- `002895fc-898c-478a-85d8-fd771f6eda53`

## Actual measurements

| Metric | Measured result |
| --- | ---: |
| Submitted / accepted / succeeded | 10 / 10 / 10 |
| Failed / retried / timed out | 0 / 0 / 0 |
| Output validation failures | 0 |
| Upload-inclusive completion | 1104.4413 ms (1.1044413 s) |
| Successful throughput over that interval | 9.054352 jobs/s |
| Mean persisted job latency | 470.6103 ms |
| Median (p50) persisted job latency | 470.2920 ms |
| Nearest-rank p95 persisted job latency | 541.7500 ms |
| Mean persisted attempt duration | 19.0633 ms |
| Median / p95 persisted attempt duration | 19.7865 / 25.5710 ms |
| Mean initial pre-claim wait | 451.5470 ms |
| Highest combined sampled Go working set | 179,621,888 bytes (171.3008 MiB) |
| Actual worker count | 1; owned process and exact RabbitMQ consumer tag verified |

Job latency is PostgreSQL completion minus creation, including queueing and any retries. Attempt duration is persisted completion minus claim/start; it is not pure processor time. Initial pre-claim wait is first attempt start minus job creation and includes outbox/dispatch/delivery time. Pure RabbitMQ queue residence time is **UNAVAILABLE**.

Median averages the middle pair for these ten observations. p95 uses nearest rank ceil(0.95*n), so it is the maximum for n=10. There is only one campaign and no estimate of between-run variability. Jobs share the same queue and are not independent experimental repetitions.

The monotonic workflow window includes fixture revalidation/multipart preparation, uploads, server validation, delivery, processing, resource observations and terminal-state polling. Builds/startup and post-completion output verification/full exports are excluded. Polling overhead is material for these tiny jobs. This is not a worker-only throughput measurement.

## CPU, memory, sampling and storage

| Process | Samples | Observed CPU delta | Highest sampled working set | OS process-lifetime peak working set |
| --- | ---: | ---: | ---: | ---: |
| api | 7 | 31.250 ms | 58.7422 MiB | 58.7422 MiB |
| worker | 7 | 140.625 ms | 59.0195 MiB | 59.0195 MiB |
| dispatcher | 7 | 0.000 ms | 53.5391 MiB | 53.5391 MiB |

There were 21 process observations across 7 sequential three-process passes. The configured polling delay is 500 ms plus query/management overhead; checks also occur during submission. Actual pass-to-pass gaps were 4.6828–506.8070 ms, averaging 183.9766 ms. This is not a fixed-frequency sampler.

Combined sampled memory sums the three observations within each pass, then takes the maximum pass sum. It is not unique physical RAM or an instantaneous whole-system peak. The 512 MiB threshold is a sampled abort safeguard, not a hard OS cap. Process-lifetime peaks are reported separately, even though they equal sampled maxima in this run. Windows CPU counters are coarse: the dispatcher counter did not advance between sampled endpoints; its observed zero is not an unavailable value or a claim that dispatching used no CPU.

- Engine input files: 131,489 logical bytes.
- Engine output files: 676,509 logical bytes.
- Combined input/output storage: 807,998 logical bytes.
- Remaining staging-file bytes: 0.
- Storage figures exclude directory/NTFS allocation, duplicated fixture originals, source archives, executables and configuration. Container/WSL memory, total-system peak memory and pure processor time are **UNAVAILABLE**; they were not inferred.

## Dataset and hardware

The fixtures are original deterministic textured/geometric patterns, alternating PNG and JPEG (quality 82), with controlled PNG transparency. They are small synthetic images, not representative guest documents or phone photographs. Exact byte hashes below identify the files used; encoded bytes may differ with another Go encoder version.

| Fixture | Dimensions | Bytes | SHA-256 |
| --- | --- | ---: | --- |
| `fixture-01.png` | 320×240 | 4,991 | `9396fd38cb10db2a38aa04db3b0a9f35ef874a73cc99c1c90278ecdb4fb2616a` |
| `fixture-02.jpg` | 384×288 | 20,406 | `7264f2e073ee438f6a5f5d02aaf482cafa4c6d0a06d755a53e3a47297817d0bf` |
| `fixture-03.png` | 448×240 | 6,715 | `29ddd6bced0b83f4083facfd6a5bb2962740a4239c80ee814262152e4e9e4812` |
| `fixture-04.jpg` | 320×288 | 17,297 | `f721c9e8ca4d23e013ed94ff22e7b9bf903bae26176c6fd1adc48dd824d2b4b0` |
| `fixture-05.png` | 384×240 | 6,128 | `f45618dcb0adfb372430bfefbe483e6bc118f4e4158f852ca1d572af3105e56c` |
| `fixture-06.jpg` | 448×288 | 24,847 | `90cce9aadb59dfcdb9960ca2fce33de047d6a98829d0316369e4869c3474eff2` |
| `fixture-07.png` | 320×240 | 5,607 | `8a7d42b09b0bdc5b49c9d961b2271a1701c48aad698b78e91294088c677b0002` |
| `fixture-08.jpg` | 384×288 | 21,373 | `4fb620ee4263a5525cf8b45c526b66e3786a517bb1df4df60ee9ac0ec06b1f56` |
| `fixture-09.png` | 448×240 | 6,276 | `b4771deb09dbecd69b7f3a8f0f177b8e659d6dc11171f9cdcba5fdfb30297f17` |
| `fixture-10.jpg` | 320×288 | 17,849 | `5ec8242dbb070aa41e353d112c62791e7374593a055e271fa4cbd67a8ef3f346` |

- CPU: Intel(R) Core(TM) i7-10700 CPU @ 2.90GHz; 16 logical CPUs.
- OS: Windows amd64, native build 10.0.26200; physical memory reported as 17,083,887,616 bytes (16 GB machine).
- Native preflight: 5.250 GiB available physical memory and 216.300 GiB temporary-drive space.
- Go: `go version go1.27.0 windows/amd64`.
- PostgreSQL: PostgreSQL 17.11 (Debian 17.11-1.pgdg13+2) on x86_64-pc-linux-gnu, compiled by gcc (Debian 14.2.0-19) 14.2.0, 64-bit.
- RabbitMQ: 4.3.6.
- One API, one dispatcher and one worker; GOMAXPROCS=1 each, prefetch one, unchanged 30 s lease / 5 s heartbeat and three-attempt policy. Existing PostgreSQL/RabbitMQ containers were reused; no downloads/builds of application containers were needed.

## Evidence and independent reproduction

The seven original files are unchanged: environment.json, fixtures.json, run-manifest.json, jobs.csv, attempts.csv, resources.csv and summary.json. Every submitted image mapped uniquely to a returned job/input ID and a persisted outcome. All ten HTTP thumbnail downloads passed full PNG decoding and persisted metadata checks; retained output files were independently decoded again with Pillow. CSV and JSON IDs/timestamp instants/metadata/resource observations correspond to the same run.

The original runtime session and full retained evidence are local outside Git. A reviewed copy of the seven raw exports is now in [benchmarks/v060/10x1](../benchmarks/v060/10x1). The run ID is `0679cc9e-73ce-4929-9454-8dee62b182f4`.

The retained directory contains raw-artifacts/, fixtures/, validated-thumbnails/, harness-source-at-run/, independent-baseline-audit.json, preservation snapshots, verify-baseline.py and a read-only recompute-metrics.py. No private runtime configuration or credentials were copied into raw-artifacts/. Secret scanning of all seven exports passed.

To independently reproduce timing distributions and throughput without connecting to services or running a workload:

```powershell
python <retained-evidence>/recompute-metrics.py <retained-evidence>/raw-artifacts
```

The executed independent verifier also checked all three binary hashes, all 69 exact release source blobs, CSV/manifest correspondences, full output decoding, input hashes, CPU deltas, memory maxima, worker identities and cleanup. Mean latency/attempt/pre-claim values are derived from raw persisted timestamps and retained in independent-baseline-audit.json; the original summary schema contains median/p95 rather than mean fields. No original artifact was rewritten.

## Safety, preservation and scope

The initial RAM check was below 2 GiB, so no workload started then. Execution proceeded only after the user freed memory and the resource floor passed. No measured workload failed or was retried.

The dedicated cloudforge_benchmark namespace was idle before execution, with only the two previous smoke jobs, no unpublished events, no consumers and no ready/unacknowledged messages. Development/test database connection counts were zero. Dedicated restricted credentials, ignored local configuration and a fresh per-run storage root were verified. Available disk exceeded the 1 GiB floor and the conservative 18.5 MiB profile image-storage bound, within the engine 256 MiB storage budget.

Afterward all three owned application processes exited gracefully without forced termination. The broker returned to zero consumers/ready/unacknowledged messages. Existing infrastructure remained running and healthy as found.

Development stayed at migration 7 with 16 jobs, 16 outbox events, four batches, ten batch-image rows and six attempts. All five full-table fingerprints, 20 development storage-file hashes, three private configuration-file hashes and two named-volume identities matched before/after. All 195 prior smoke-evidence files and previous smoke database records remained unchanged. The benchmark namespace now contains the two smoke jobs plus ten new succeeded jobs, with twelve published outbox events; nothing was reset or purged.

The only repository file added/changed during checkpoint 1C is this report, docs/benchmark-10-image-validation.md. Existing checkpoint 1A/1B changes remain uncommitted. Additional audit/raw/source/fixture copies are outside the repository. No processing-engine, API, worker, dispatcher, storage, migration, UI or public README files changed. No commit, push, merge or tag ran.

## Recommendation

A separately approved ten-image/two-worker comparison is reasonable given the observed resource headroom, valid ownership/consumer evidence, successful outputs and clean shutdown. Repeat the memory/disk/isolation preflight first. Keep the same fixtures/configuration and one repetition; do not assume a speedup. Fixed polling, shared local services and tiny images may dominate the workflow result. No two-worker, 25-image or further experiment is authorized by this completed checkpoint.
