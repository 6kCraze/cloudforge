# Historical v0.6.0 raw results

These four directories contain the seven machine-readable exports from the **original** single-run v0.6.0 thumbnail experiments. They were copied file by file from retained local evidence and each copy was checked against its source SHA-256. The allowlist excluded private runtime configuration, logs, uploaded files and temporary sessions. The exports were scanned for personal paths, connection URLs and secret-looking strings before inclusion; the only matching text was the field name `non_secret_configuration`.

| Directory | Images | Workers | Run ID |
| --- | ---: | ---: | --- |
| `10x1` | 10 | 1 | `0679cc9e-73ce-4929-9454-8dee62b182f4` |
| `10x2` | 10 | 2 | `abd38557-7767-4d6f-a014-55297db6d19a` |
| `25x1` | 25 | 1 | `823deac7-e903-4210-ae80-d78c9615812a` |
| `25x2` | 25 | 2 | `056db3d1-063f-4c86-826f-7ef7067ab086` |

From the repository root, recalculate throughput, median/p95 job latency and pre-claim wait with Python 3:

```powershell
py -3 .\scripts\recompute-v060.py
```

This is read-only and does not start Docker, applications or a workload. See [methodology and limitations](../../docs/benchmarks.md) and the [25-image comparison](../../docs/benchmark-25-image-comparison.md). The run manifests explicitly record `harness_dirty: true`: the executed harness source was locally snapshotted and hashed at run time, while Git HEAD alone was insufficient to reproduce it. The current repository preserves the harness, but these results must remain a **historical v0.6.0 baseline**. No current Studio throughput claim follows from them.
