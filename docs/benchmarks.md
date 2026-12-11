# Reproducible v0.6.0 benchmarks

This opt-in harness and the four measured campaigns belong to the **v0.6.0 release engine**, not the newer Processing Studio. Unit-test fixture values are not performance results. No benchmark runs are part of ordinary application startup, `go test ./...`, the development launcher, or CI.

The preserved [10-image baseline](benchmark-10-image-validation.md), [two-worker comparison](benchmark-two-worker-comparison.md), and [25-image comparison](benchmark-25-image-comparison.md) document the original runs and their limitations. The 25-image campaigns measured 20.013858 successful jobs/s with one worker and 19.509547 with two; both completed 25/25 jobs. Each configuration ran **once**. This result does not establish a scaling gain and must not be presented as a Studio benchmark. The [smoke validation](benchmark-smoke-validation.md) documents the initial safety check.

The reviewed [raw results](../benchmarks/v060/README.md) are committed alongside a [read-only recalculation script](../scripts/recompute-v060.py). The original private runtime configuration and temporary session directories are excluded.

## Scope and release identity

The sole initial profile is `v060-thumbnail`, an upload-inclusive local workflow using the unchanged release engine at `c28942c02eae650466799ed840db98ebae552af3` (`v0.6.0`). The harness verifies the tag, streams `git archive` into a fresh temporary directory, rejects traversal/links/overwrites, and builds API, dispatcher and worker sequentially with `-p 1 -mod=readonly -buildvcs=false`. It does not create a worktree, reset a checkout, move a tag or migrate a database.

`GOTOOLCHAIN=local`, `GOPROXY=off` and `GOSUMDB=off` prevent automatic toolchain/module downloads. Archive commands use command-local `core.autocrlf=false` and `core.eol=lf`; the user's Git settings remain unchanged. The existing local Go toolchain and cached release dependencies are prerequisites. Record engine SHA, binary hashes, harness Git HEAD, dirty status and a hash of the harness sources separately. A dirty harness needs its exact source retained/committed before publishing reproducibility claims; its HEAD alone does not identify those changes.

## Commands

From the repository root in PowerShell:

```powershell
# Offline only: no sockets, engine builds, fixture generation or application startup.
.\scripts\benchmark.ps1
.\scripts\benchmark.ps1 -Images 25 -Workers 2 -Repeat 3

# Historical profile: execution requires the dedicated benchmark namespace.
.\scripts\benchmark.ps1 -Smoke -Images 2 -Workers 1 -Repeat 1 -Run
.\scripts\benchmark.ps1 -Images 10 -Workers 1 -Repeat 1 -Run
.\scripts\benchmark.ps1 -Images 10 -Workers 2 -Repeat 1 -Run
```

Default repetitions: one. Maximum: three sequential experiments, with no overlapping workers/runs. Maximum workers: two. `-Images 2` requires `-Smoke`, one worker and one repetition; smoke results are never valid scaling measurements. `-TimeoutSeconds` is 10–300 (default 120) for workload submission/polling/verification. Engine preparation has a three-minute bound and startup a separate 30-second bound. HTTP calls have three-second deadlines. Failures stop later repetitions and retain evidence.

The equivalent Go CLI is `go run -p 1 -mod=readonly ./cmd/benchmark --images 10 --workers 1`; only `--run` permits execution. The wrapper limits harness `GOMAXPROCS` to two; each engine process uses one. It restores caller environment settings afterward.

The offline preflight requires a valid `.env.benchmark`, a matching local release tag, supported arguments, and adequate free memory/disk. It does **not** certify live credentials, provisioning, schema, permissions, queue state, networking, process ownership or available cached dependencies.

## Dedicated namespace: operator prerequisite

Copy `.env.benchmark.example` to ignored `.env.benchmark`. Supply independently generated, URL-encoded passwords of at least 16 characters; placeholders are rejected. Only these keys are accepted:

- `BENCH_DATABASE_URL`: explicit local port, database and role both `cloudforge_benchmark`, `sslmode=disable`.
- `BENCH_RABBITMQ_URL`: explicit local port, vhost and account both `cloudforge_benchmark`.
- `BENCH_MANAGEMENT_URL`: credential-free HTTP URL, explicit port, same local hostname as AMQP. Management authentication uses the dedicated AMQP account.

Use consistent `127.0.0.1` or `localhost` addresses. No remote hosts, URI overrides, redirects, inherited `PG*` settings, development configuration, test configuration or credential fallback. Runtime child environments are generated from an allowlist, not copied from `.env`/`.env.test` or inherited application variables.

**Provisioning is intentionally not automated.** No namespace was provisioned or connected during checkpoint 1A harness construction. The separately approved checkpoint 1B operator setup and single smoke run are documented in [smoke validation](benchmark-smoke-validation.md). For another environment, an operator must approve/setup the following in the existing PostgreSQL and RabbitMQ containers before a smoke run. The harness never starts containers or applications without `-Run` and never creates/migrates/resets a database.

1. Create a new `cloudforge_benchmark` login with `NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`, no role memberships, and a private password (use `psql`'s password prompt). Do not alter an existing role without inspecting it.
2. Create database `cloudforge_benchmark`, owned by the existing provisioning administrator or a separate non-login owner, **not** the runtime role. Revoke public database privileges and grant the benchmark role `CONNECT` only.
3. Apply the seven existing released migrations to that new database using the pinned migration tool and a provisioning identity, after explicitly confirming the connection database is `cloudforge_benchmark`. No new migration is required. Do not run down/reset operations or use integration fixture cleanup.
4. In the benchmark database only, revoke public schema creation. Grant the runtime role `USAGE` on `cloudforge`, `SELECT/INSERT/UPDATE` on its five application tables (`jobs`, `outbox_events`, `batches`, `batch_images`, `job_attempts`), and `SELECT` on `public.goose_db_version`. It needs no `DELETE`, object ownership, schema/database `CREATE`, or role administration.
5. In RabbitMQ create vhost/account `cloudforge_benchmark`. Give the account only the `management` tag and permissions only on that vhost. Configure/write/read permissions can be restricted to `^cloudforge\.jobs(\.v1)?$`.
6. In that vhost create durable direct exchange `cloudforge.jobs`, durable queue `cloudforge.jobs.v1`, and binding routing key `job.ready`. Do not add messages. Use the existing management UI or approved administrative tooling. No administrator credentials go into `.env.benchmark`.

An existing/busy namespace is a review blocker, not permission to purge it. Future runs retain completed database records. A timed-out run can leave recoverable work; review/recover it separately before another benchmark. Never clear it merely to obtain a clean chart.

Live preflight verifies the runtime database/user and restricted privileges, migration 7, no unfinished jobs/unpublished outbox rows, no development/test database connections, dedicated broker account/vhost visibility, and a durable empty queue with no consumers/unacknowledged deliveries. Process inventory refuses development application executables, other Go commands and Go test executables. A Windows named mutex prevents overlapping harness invocations. These checks cannot prevent an unrelated operator starting another workload afterward; maintain an exclusive benchmark window.

## Workload and mapping

Ten images use requests of **4 + 4 + 2**. Twenty-five use **4 + 4 + 4 + 4 + 4 + 4 + 1**. Requests are sequential, and jobs can execute while later uploads occur. This is a harness-side experiment grouping, not a native logical batch and not one atomic transaction.

Generated fixtures alternate PNG/JPEG with original deterministic patterns, dimensions 320–448 by 240–288, JPEG quality 82 and controlled PNG transparency. Each encoded file must be at most 256 KiB. Full decoding, dimensions, encoded size and SHA-256 are recorded in `fixtures.json` and checked again before upload. Pixel generation is deterministic; exact encoder bytes may change between Go versions, so retain/version/hash the actual dataset and use the same Go version when comparing runs. Do not substitute user documents.

Upload filenames contain the unique run UUID. Every accepted response must contain exactly one unique input/job per requested fixture with matching name, type, dimensions, size and format. The observer reconciles those associations against PostgreSQL, including the job payload's input UUID, and checks stored input hashes and successful PNG downloads. No POST is automatically retried: a lost/failed response can conceal a committed transaction. A final read-only query by run-prefixed filenames retains discoverable jobs even after an uncertain response, and the run remains unsuitable for scaling.

## Metric definitions

| Metric | Definition |
| --- | --- |
| Observation window | Monotonic elapsed time from immediately before first upload to all-terminal observation, or final evidence observation after abort. Uploads, API validation, outbox delivery, queueing and polling overhead are included. Startup/builds and successful post-completion downloads are excluded. |
| Successful throughput | Observed succeeded jobs / observation-window seconds. Failures, pending jobs and missing mappings are separate. A nonpositive/missing window yields null, not an invented rate. Failed/timed-out runs remain exported. |
| Persisted job latency | PostgreSQL `completed_at - created_at` for terminal jobs with valid nondecreasing timestamps; includes waiting and retries. Both success/failure outcomes remain identifiable in raw rows. |
| Attempt duration | Persisted attempt completion minus start for finished attempts, including failed/expired attempts. Not pure CPU/image-transform time. Running or invalid/missing times are excluded and counted where applicable. |
| Batch completion | `all_terminal_observed_ms` for all expected jobs, including failed outcomes. Null for incomplete submission/runs. This groups multiple server batches and includes uploads and observation delay. |
| Median | Sort observations; middle value for odd sample counts, average of the two middle values for even counts. |
| p95 | Nearest rank: sorted element at one-based `ceil(0.95 * n)`. Null for no observations. Always publish `n`. With 10 samples p95 is the maximum. |
| CPU | Per-process difference between first and last cumulative user+kernel CPU samples. One sample gives null. Startup/teardown outside those samples are omitted. CPU percentage and total-system CPU are not inferred. |
| Memory | Maximum observed working set per process, separately from Windows' process-lifetime peak working set. Sampling does not establish an unsampled instantaneous peak. Working sets are not summed into unique physical memory consumption. |

Raw PostgreSQL job/attempt timestamps retain explicit RFC3339 offsets in the manifest; CSV timestamps and run/resource timestamps use UTC. Both representations identify the same instants. Client durations use a monotonic clock. Do not subtract timestamps across clocks. Polling targets 500 ms **plus** sequential query, sampling and management-call overhead. Client fixture revalidation/multipart preparation and small manifest checkpoints are included. Full CSV/summary exports occur outside the successful measurement window. Instrumentation overhead is part of the measured workflow. Very short jobs may finish before a resource sample; sample count and CPU-window limitations must accompany results. Windows CPU accounting can be coarse enough to report an observed zero delta for a very short process interval; that differs from an unavailable observation.

Worker verification requires live harness-owned application processes plus exactly the expected unique RabbitMQ consumer tags, benchmark user/vhost/queue, manual ACK and prefetch one. Evidence is saved before submission, during polling and after terminal observation. An unverified count invalidates scaling. Output validation failure, missing timestamps, incomplete outcomes or other recorded issues also invalidate scaling. A failed run's diagnostic throughput is not a successful scaling result.

## Evidence layout and recalculation

Each explicitly executed invocation creates a fresh `%TEMP%/cloudforge-bench-session-…` containing:

```text
session.json                  invocation status, including preflight/build blockers
engine/                       extracted pinned source
bin/                          pinned release binaries
private/<run-id>.json          generated runtime configuration: CONTAINS SECRETS
fixtures-<run-id>/             original generated input files
storage/<run-id>/              inputs and attempt outputs, retained
results/<run-id>/
  environment.json
  fixtures.json
  run-manifest.json
  jobs.csv
  attempts.csv
  resources.csv
  summary.json
```

**Publish reviewed `results/` files only. Never upload `private/` or the entire session directory.** No credentials, URLs, raw process errors, request payload text or private environment values are included in the export schema. Engine stdout/stderr are not exported; investigate failures using stage classifications and persisted outcomes rather than attaching unreviewed logs. Temporary files inherit the user's temporary-directory ACL; do not use a shared/untrusted temporary directory.

Schema version 1: the manifest holds run/engine/harness identity, kind, timestamps, window, request groups, returned batch/job IDs, worker verification, job/attempt rows, resource samples, binary hashes, status and bounded issue codes. `environment.json` records OS/build, architecture, CPU model, logical CPU count, physical-memory capacity/availability, temporary-drive space, Go and service versions, and allowlisted policy settings. It contains no connection URLs or actual private storage paths.

CSVs mirror manifest rows with UTC RFC3339 timestamps; missing fields are blank. Summary JSON is calculated solely by `benchmark.Summarize(manifest)`. To reproduce a result, decode `run-manifest.json`, call that function, and compare with `summary.json`. Deterministic tests enforce this round trip. Each file is written/synced to an owned `.next` file before replacement; all seven files are not one transaction. CSVs provide tabular inspection; the manifest retains full numeric precision and is authoritative if an abrupt interruption leaves stale/missing derivative files. A manifest still marked preparing/running is interrupted evidence, not a completed benchmark. Retain partial/failed/cancelled/timed-out runs, not just successful summaries.

## Resource budgets and shutdown

Execution currently targets Windows. Offline/live resource preflight requires at least **2 GiB free physical memory** and **1 GiB temporary-drive space**. Sampling repeats those checks during the workload and aborts if combined owned-process working sets exceed **512 MiB**. These are conservative abort thresholds, not hard OS memory limits; sampling can miss short spikes. The isolated storage still has the release engine's 256 MiB cap. Repeated sessions consume disk because no image/source/database cleanup is automated.

API/dispatcher/workers are hidden owned processes built under the session directory. The API's temporary port must be attributed to its owned PID before uploads; the released engine still binds all interfaces. No network-binding change is made by this tooling. Maintain the local firewall and do not expose this unauthenticated local app.

Windows job-object ownership provides kill-on-close for attached children, including bounded engine builds. On ordinary exit the harness first requests a console break, waits up to three seconds, then terminates remaining owned handles. A forced stop may leave an unfinished leased job requiring recovery; evidence/files are retained. No process-name kill, database cleanup, queue purge, container stop, Docker build/pull, volume removal or machine-wide Docker/WSL setting occurs. Attachment failures stop execution. Abrupt OS termination during the small process-start/attachment gap cannot be completely eliminated.

## Approval gates and limitations

1. Review checkpoint 1A code and deterministic validation.
2. Approve isolated provisioning, verify its targets/privileges, and approve a two-image smoke separately.
3. Smoke must prove pinned builds, connectivity, owned worker/consumer verification, complete mapping, valid downloads, exports and child cleanup while preserving development data.
4. Approve one 10-image/one-worker run. Inspect resources, timestamps and evidence before a two-worker comparison or repetitions.
5. Proceed to 25 only after successful 10-image runs stay within budgets, mappings/downloads are complete, consumers/counts are verified, and summaries reproduce from raw evidence. Alternate one/two-worker order and retain each run; no linear speedup is assumed.

No 50/100-file profiles, queue-drain profile, pure processor timer, recovery-duration experiment, container/WSL consumption, charts, hosted UI, larger application batches or new processing operations are implemented here. Existing deterministic crash tests remain separate reliability evidence, not performance measurements. Management statistics can lag; readiness requires actual consumer identity and failures stop rather than guessing. One local disk, shared services, sequential confirmed publication and instrumentation can dominate these small workloads. Results will describe this machine and dataset, not production capacity.

## Deterministic validation only

```powershell
$env:GOMAXPROCS = '2'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
go test -p 1 ./internal/benchmark ./cmd/benchmark -count=1
go vet -p 1 ./internal/benchmark ./cmd/benchmark
.\scripts\benchmark-tooling-tests.ps1
```

These exercise calculations, fixture/mapping validation, exports and rejection paths. Broker tests use an in-memory HTTP transport; no live server/socket or engine application is started. PowerShell wrapper tests stub Go even when testing flag forwarding. They cannot replace the explicitly approved future smoke test.
