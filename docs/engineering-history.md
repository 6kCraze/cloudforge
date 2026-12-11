# Engineering milestones

The [README](../README.md) describes the current product; [architecture](architecture.md) describes its implemented reliability boundaries. These milestones preserve how the design evolved.

| Phase | Concern introduced | Code/release evidence | Design and test evidence |
| --- | --- | --- | --- |
| V0 | Local PostgreSQL, configuration, migration tooling | [707e64f](https://github.com/6kCraze/cloudforge/commit/707e64f) | [Roadmap](roadmap.md), [development setup](development.md) |
| V1 | Synthetic SHA-256 jobs, polling worker, `running`, `SKIP LOCKED` | [5e708c4](https://github.com/6kCraze/cloudforge/commit/5e708c4) | [Original architecture and deliberate stuck-running crash](v1-architecture.md) |
| V2.1 | Durable local broker and management interface | [49e7b0a](https://github.com/6kCraze/cloudforge/commit/49e7b0a) | [RabbitMQ infrastructure](v2-rabbitmq-infrastructure.md) |
| V2.2 | Atomic job and publication intent | [b92a919](https://github.com/6kCraze/cloudforge/commit/b92a919) | [Transactional outbox](v2-2-transactional-outbox.md) |
| V2.3 | Sequential confirmed, mandatory publication | [50d3797](https://github.com/6kCraze/cloudforge/commit/50d3797) | [Dispatcher and duplicate window](v2-3-outbox-dispatcher.md) |
| V2.4–2.5 | Manual ACK, duplicate handling, failure validation | [8c28b70](https://github.com/6kCraze/cloudforge/commit/8c28b70), [v0.2.0 tag](https://github.com/6kCraze/cloudforge/tree/v0.2.0) | [Worker consumption](v2-4-rabbitmq-worker.md), [failure matrix](v2-failure-matrix.md), [validation](v2-5-validation-report.md) |
| V3 | Two competing workers and deterministic concurrent claims | [v0.3.0 tag](https://github.com/6kCraze/cloudforge/tree/v0.3.0) | [Scaling proof](v3-multiple-workers.md) |
| V4 | Real thumbnail processing, bounded uploads and batch browser UI | [v0.4.0 tag](https://github.com/6kCraze/cloudforge/tree/v0.4.0) | [Image workflow](v4-image-workflow.md) |
| V5 | Leased ownership, attempt fencing, recovery and bounded retries | [v0.5.0 tag](https://github.com/6kCraze/cloudforge/tree/v0.5.0) | [Ownership](v5-safe-ownership.md), [fault validation](v5-recovery.md) |
| V6 | Interactive system experience, safe local launcher, CI, portfolio | [v0.6.0 tag](https://github.com/6kCraze/cloudforge/tree/v0.6.0) | [Experience](v6-system-experience.md), [tooling](v6-engineering-validation.md), [portfolio](v6-portfolio-validation.md) |
| Processing Studio image work | Durable resumable logical batches, resizing and format conversion | [PR #3](https://github.com/6kCraze/cloudforge/pull/3), merged at [e039b6b](https://github.com/6kCraze/cloudforge/commit/e039b6b) | [Batch contract](processing-studio-batches.md), [image operations](processing-studio-image-operations.md) |
| Historical measurement | Pinned v0.6.0 harness and single-run 10/25-image observations | [29b1428](https://github.com/6kCraze/cloudforge/commit/29b1428) on an unreleased branch | [Method and raw evidence](benchmarks.md); results are not Studio measurements |
| Portfolio expansion branch | Separate CSV workload, persisted attempt API and loopback defaults | [780e005](https://github.com/6kCraze/cloudforge/commit/780e005), [f234b04](https://github.com/6kCraze/cloudforge/commit/f234b04); review before merging | [CSV contract](csv-validation.md), [local security boundary](security-boundaries.md) |
| Studio measurement | Opt-in native-batch comparison, fixed hashed fixtures and raw JSON | [d5b0658](https://github.com/6kCraze/cloudforge/commit/d5b0658) protocol on an unreleased branch | [Protocol](studio-measurement.md), [six-run local comparison](studio-10-image-comparison.md); no production scaling claim |

## The failure that motivated recovery

V1 deliberately left a job stuck in `running` when its worker crashed. V2 RabbitMQ redelivery alone did not repair that PostgreSQL state: a replacement worker refused to claim an already running job. The historical `TestUnackedDeliveryIsRedeliveredAndRunningJobIsNotReexecuted` demonstrated this limitation. V5 adds the database lease/recovery/outbox mechanism that resolves it. These older reports describe the system at their version, not current guarantees.

Do not repeat the historical 50-million-iteration crash demo for routine smoke testing. Current deterministic integration cases exercise ownership and recovery using small or blocking processors. Graceful Ctrl+C is different from a forced crash: intake stops and the current delivery is allowed to reach a durable decision.

## Synthetic compatibility

With the normal application running:

```powershell
$body = @{ type = 'synthetic.sha256'; payload = @{ text = 'hello CloudForge'; iterations = 1000 } } | ConvertTo-Json
$job = Invoke-RestMethod -Method Post -Uri http://localhost:8080/v1/jobs -ContentType application/json -Body $body
Invoke-RestMethod "http://localhost:8080/v1/jobs/$($job.id)"
```

See the [ADRs](adr/) for the original technology and messaging decisions. Later Processing Studio work continues beyond the V6 release; use Git commits, PRs and tags to distinguish what was shipped from work still on a branch.
