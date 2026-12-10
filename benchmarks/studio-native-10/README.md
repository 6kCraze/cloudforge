# Current Studio 10-image measurement

These are the seven raw JSON exports from one opt-in local measurement invocation, plus a recomputed `summary.json`. Each copied raw file was checked against its source SHA-256 before Git staging; Git may normalize text line endings. No credentials, private paths, uploaded user files or database dumps are included.

The tested application commit is `be51475e4421c2a9becb62ece64b93820fda5920`, with `source_dirty: false`. This is a Processing Studio native logical batch through real HTTP handlers, PostgreSQL, outbox dispatch, RabbitMQ and one or two workers sharing one Go test process. It is **not directly comparable** to the older v0.6.0 separate-process benchmark. Per-service CPU and memory were unavailable.

Recalculate from these raw files without starting a workload:

```powershell
py -3 .\scripts\summarize-studio-benchmark.py .\benchmarks\studio-native-10
```

The [method](../../docs/studio-measurement.md), [comparison report](../../docs/studio-10-image-comparison.md) and [chart](../../docs/images/studio-10-image-comparison.png) explain the timing boundaries, observed variation and limits. All 60 accepted jobs succeeded on one attempt with matching fixture and output hashes across runs. These six small, ordered runs support only a local observation, not a production capacity or general scaling claim.
