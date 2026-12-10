# Capability and evidence matrix

This page separates observed behavior from a target or an unrun experiment. It is a review aid, not a claim that every local branch feature has been released.

| Capability | Measurable outcome and acceptance | Evidence now | Status |
| --- | --- | --- | --- |
| Durable image batches | 25 manifest items accepted, individually resumable; completed counts match PostgreSQL | [Batch contract](processing-studio-batches.md), isolated integration tests, [successful main CI](https://github.com/6kCraze/cloudforge/actions/runs/48416481550) | Merged in [PR #3](https://github.com/6kCraze/cloudforge/pull/3) |
| Worker recovery and fencing | A stale attempt cannot commit; abandoned work eventually reaches a terminal state within three attempts | [V5 fault validation](v5-recovery.md), targeted crash/recovery tests | Released in [v0.5.0](https://github.com/6kCraze/cloudforge/tree/v0.5.0) |
| Historical thumbnail performance | 10 and 25 fixed images, one/two workers, every output verified; report successful jobs/s, batch time, median/p95 latency and wait, CPU/memory observations | [v0.6.0 raw files](../benchmarks/v060/README.md), [recalculation](../scripts/recompute-v060.py), [chart](images/benchmark-25-image-comparison.png) | Measured once per configuration; no repeatability/scaling claim |
| CSV second workload | One input creates exactly one job/outbox intent; replay is stable; all accepted rows accounted for; downloads match the winning attempt | [CSV contract](csv-validation.md), `TestCSVDurableJobHTTPAndFencing`, `TestCSVWorkflowAcrossOutboxBrokerAndWorker` | Implemented on portfolio branch; migration 11 required |
| Studio native batch comparison | Three sequential 10-image runs for one and two workers; all outputs correct; fixed hashes; median throughput ratio and variability reported | [Opt-in protocol](studio-measurement.md) and JSON runner | Measurement pending resource preflight and review; no current result claim |
| Local exposure boundary | API, database, AMQP and broker UI bind to loopback by default; malformed bind host rejected | [Security boundary](security-boundaries.md), config tests, Compose mapping | Implemented on portfolio branch; no public-hosting claim |

The Studio comparison gate is deliberately small: all 60 jobs across six 10-image runs must succeed without retries, output hashes must agree, the source must be a clean commit, the two-worker median throughput must exceed one-worker by at least 20%, and within-configuration throughput coefficient of variation must be at most 15%. A missed gate is reported as an unfavorable or inconclusive result, not hidden. The application remains useful even if the comparison gate is missed.
