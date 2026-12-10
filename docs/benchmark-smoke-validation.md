# Checkpoint 1B: isolated benchmark smoke validation

On October 29, 2026, exactly one smoke workload ran: two generated images, one API, one dispatcher and one worker. No 10/25-image workload, repeat matrix, recovery experiment or stress test ran. This is functional validation, not representative performance evidence or a scaling claim.

## Verified identity and isolation

- Branch: `feature/processing-studio-benchmarks`; harness Git HEAD `ea0639e9e4dd281d5218784871ebe78b789dbfe4`, with uncommitted tooling changes.
- Engine: released `v0.6.0`, commit `c28942c02eae650466799ed840db98ebae552af3`. Main and the annotated release tag were preserved.
- Smoke run: `0ec318a3-e23d-429d-b625-f13bb3923968`.
- Executed harness-source digest: `778b74db7b4838890ff339263f9d5906a69b64a5100617c91ec62821f728115c`. An exact matching source snapshot was retained outside Git. Subsequent archive-policy/documentation corrections are separate from that executed snapshot.
- Dedicated database, runtime role, RabbitMQ vhost and account: `cloudforge_benchmark`. Their names were absent before creation. Existing containers and volumes were reused.
- The new database received the seven existing release migrations using a separate provisioning identity and pinned migration executable. The runtime role has the required table SELECT/INSERT/UPDATE permissions, no job DELETE, no schema/database CREATE, no elevated role flags/memberships and no database ownership.
- The broker runtime account has only the management tag and access only to the benchmark vhost, with permissions restricted to the CloudForge exchange/queue names. Its empty durable queue was bound with `job.ready` before execution.
- Runtime configuration was generated in ignored/private locations. Storage was a new per-run temporary directory, distinct from development uploads. No secrets were found in the seven exported result files.

## Observed outcomes

| Input | Job | Persisted outcome | Attempts | HTTP thumbnail verification |
| --- | --- | --- | --- | --- |
| `fixture-01.png`, 320×240, 4,991 bytes | `fe6e6f10-4ac7-414a-8099-961aad0f6ce7` | succeeded | 1 | Valid PNG, 320×240, 4,991 bytes |
| `fixture-02.jpg`, 384×288, 20,406 bytes | `37705dbd-572b-457e-81f0-f887e3cdfeab` | succeeded | 1 | Valid PNG, 320×240, 107,560 bytes |

Both jobs belong to server batch `7b7886d1-bd31-4afd-a5ad-8fa514289e61`. Unique file/job/input associations and stored input hashes were checked. The database contains two published outbox events and two succeeded attempt records. The harness verified exactly its expected worker consumer tag, manual acknowledgements and prefetch one before/during/after processing. After shutdown the broker had no consumers, ready messages or unacknowledged messages.

Both thumbnails were downloaded and fully decoded by the harness; dimensions, format, byte length, job ID and winning attempt matched persisted output metadata. Retained PNG files were independently decoded again with Pillow and checked against database metadata.

## Measurement audit and resources

All seven artifacts were present: environment, fixture, manifest and summary JSON; job, attempt and resource CSV. Job/attempt IDs, outcomes, timestamp instants and output metadata matched across representations. Independent calculations reproduced persisted job latency, attempt durations, median, nearest-rank p95, completion time, diagnostic throughput and per-process resource aggregates. No throughput number is promoted here as a benchmark claim. The run is classified `smoke` and invalid for scaling comparisons by design.

There were 12 real resource observations across four sequential three-process sampling passes. The largest combined sampled API/dispatcher/worker working set was **90,521,600 bytes (86.328125 MiB)**, below the 512 MiB abort threshold. This is sampled working-set evidence, not a simultaneous whole-system peak or an OS-enforced memory cap. OS process-lifetime peaks are separately retained. Initial available RAM exceeded 5 GiB and temporary-drive space exceeded 200 GiB.

All three owned application processes exited gracefully; no forced termination was needed. No application process was left running. The existing PostgreSQL and RabbitMQ containers were left healthy as found; volumes were preserved.

## Preservation and tooling corrections

Development remained at migration 7 with 16 jobs, 16 outbox events, four batches, ten batch-image rows and six attempts. Before/after fingerprints of all five complete tables matched, including the preserved V3 demonstration records. All 20 development storage files retained their paths, sizes and SHA-256 hashes. Existing environment-file hashes and both named-volume identities matched. No development/test cleanup, down migration, DROP, TRUNCATE, queue purge or volume deletion ran.

Tooling corrections aligned the namespace with the approved name and added persisted output metadata to manifests/CSV and HTTP validation. The post-run source audit also discovered that host `core.autocrlf=true` changes archive text line endings: all 69 smoke engine files matched the release after Git's configured normalization. Future harness archives now disable that conversion per command; a separate read-only export verified all 69 raw blobs exactly, without another workload or changing global Git settings.

The independent PowerShell verifier initially lost timestamp fractions through default DateTime-to-string conversion; it was corrected to retain original timestamp strings. This was a verifier defect, not altered smoke measurements. Raw smoke artifacts were retained unchanged.

Targeted Go tests, native read-only Windows probes, vet and stubbed PowerShell wrapper checks passed. No processing-engine, migration-history or UI code was changed. No commit, push, merge or tag was performed.

## Next gate

The single smoke workload passed. The platform is ready for review and approval of one isolated 10-image/one-worker baseline. The post-smoke archive policy was checked by read-only source export and targeted tests, not by repeating the smoke. No baseline or scaling result exists yet. See [benchmark methodology](benchmarks.md) for metric definitions, isolation safeguards and limitations.

## Exact feature-branch file inventory

These 20 files comprise the uncommitted feature work (checkpoint 1A plus checkpoint 1B). Only `.gitignore` modifies an existing tracked file; the remaining 19 files are new. The real `.env.benchmark` is an additional ignored local configuration, not part of this code inventory. Private evidence, fixtures, retained thumbnails, provisioning diagnostics and the executed source snapshot remain outside the repository.

```text
.gitignore
.env.benchmark.example
cmd/benchmark/main.go
docs/benchmark-smoke-validation.md
docs/benchmarks.md
internal/benchmark/artifacts.go
internal/benchmark/benchmark_test.go
internal/benchmark/config.go
internal/benchmark/fixtures.go
internal/benchmark/metrics.go
internal/benchmark/model.go
internal/benchmark/observe.go
internal/benchmark/platform_other.go
internal/benchmark/platform_windows.go
internal/benchmark/platform_windows_test.go
internal/benchmark/run.go
internal/benchmark/safety_test.go
internal/benchmark/source.go
scripts/benchmark-tooling-tests.ps1
scripts/benchmark.ps1
```
