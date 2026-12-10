# Checkpoint 1D: controlled two-worker comparison

On October 29, 2026 (America/New_York), exactly one additional experiment ran: ten small images, two workers, one repetition. It passed. The one-worker baseline was read from its preserved raw artifacts; it was not repeated. No 25-image, queue-drain, recovery or other workload ran.

## Command and provenance

```powershell
.\scripts\benchmark.ps1 -Profile v060-thumbnail -Images 10 -Workers 2 -Repeat 1 -TimeoutSeconds 120 -Run
```

- Two-worker run: `abd38557-7767-4d6f-a014-55297db6d19a`. Baseline: `0679cc9e-73ce-4929-9454-8dee62b182f4`.
- Engine for both: `v0.6.0` at `c28942c02eae650466799ed840db98ebae552af3`; all 69 new extracted source blobs and the recorded binary hashes were independently verified.
- Branch: `feature/processing-studio-benchmarks`. Harness Git HEAD: `ea0639e9e4dd281d5218784871ebe78b789dbfe4`; source remained uncommitted.
- Both executed harness-source digests: `fab38eced99334ccf83343e67927f53a3cdcc80111afd3493666724f5291f30c`. Exact matching source snapshots are retained outside Git.
- Hardware, Go/PostgreSQL/RabbitMQ versions and non-secret policies matched. All ten fixture names, dimensions, formats, byte sizes and SHA-256 hashes matched the baseline. Every output PNG hash also matched its baseline counterpart.
- Both runs used sequential 4 + 4 + 2 uploads to the unchanged four-image API. The timer boundary and upload-inclusive definitions were unchanged.

## Observed comparison

| Metric | One worker | Two workers |
| --- | ---: | ---: |
| Accepted / succeeded jobs | 10 / 10 | 10 / 10 |
| Failures / retries | 0 / 0 | 0 / 0 |
| Upload-inclusive elapsed | 1104.4413 ms | 629.1356 ms |
| Successful jobs/second | 9.054352 | 15.894825 |
| Mean persisted job latency | 470.6103 ms | 368.0677 ms |
| Median persisted job latency | 470.2920 ms | 366.0520 ms |
| Nearest-rank p95 job latency | 541.7500 ms | 396.9960 ms |
| Mean persisted attempt duration | 19.0633 ms | 21.5333 ms |
| Median / p95 attempt duration | 19.7865 / 25.5710 ms | 21.7340 / 31.9160 ms |
| Maximum combined within-pass sampled working set | 171.3008 MiB | 144.6875 MiB |
| Sum of observed process CPU deltas | 171.875 ms | 171.875 ms |
| Resource observations / sampling passes | 21 / 7 | 24 / 6 |
| Maximum overlapping persisted running-attempt intervals | 1 | 2 |
| First submission through last accepted response | 87.6036 ms | 106.8355 ms |

Throughput ratio = 15.894824582 / 9.054351734 = **1.755490×**, or **75.5490% higher observed throughput**. Upload-inclusive elapsed time was **43.0358% lower**. This is a substantial measured difference in this pair, not proof of repeatable or linear scaling. Mean attempt duration increased; the individual operations did not become faster.

Job latency uses PostgreSQL completion minus creation. Attempt duration uses persisted completion minus claim/start and includes surrounding work; it is not pure CPU transform time. Median averages the middle two values, and nearest-rank p95 uses ceil(0.95*n), which is the maximum at n=10. The same upload/validation/dispatch/queue/processing/observation window is used in both configurations.

## Memory calculation audit

The earlier 171.30 MiB baseline value was checked before starting the new experiment. The correct statistic is max(sum of process working sets within each complete aligned sampling pass)). It was recomputed from all 21 original observations, not by automatically summing separately located maxima.

| Baseline pass | Aligned pass sum (bytes) | MiB | All individual maxima present? |
| --- | ---: | ---: | --- |
| 1 | 124,329,984 | 118.5703 | no |
| 2 | 126,107,648 | 120.2656 | no |
| 3 | 128,110,592 | 122.1758 | no |
| 4 | 128,327,680 | 122.3828 | no |
| 5 | 128,327,680 | 122.3828 | no |
| 6 | 134,950,912 | 128.6992 | no |
| 7 | 179,621,888 | 171.3008 | yes |

In baseline pass 7, at recorded UTC `2026-10-29T21:14:56.7175128Z`, API 61,595,648 + dispatcher 56,139,776 + worker 61,886,464 = **179,621,888 bytes (171.30078125 MiB)**. All three had the same recorded timestamp/elapsed value and reached their individual sampled maxima in that pass. Their peak sum therefore coincides with the aligned-pass maximum in this dataset. The original value is correct; no earlier artifact, report or metric code was rewritten.

Native process queries are sequential. Matching timestamps at the available clock resolution do not make them an atomic physical-memory snapshot. The label here is deliberately a combined within-pass sampled working-set maximum. It can miss between-pass spikes and counts shared pages in each process's working set; it is not unique physical RAM or whole-system peak memory.

The two-worker value was independently computed over all 24 observations grouped into 6 complete four-process passes. Its maximum was 151,715,840 bytes in pass 6, not an assumed sum of unrelated maxima. The recorded within-pass elapsed spread was 0.0000 ms; native calls are still sequential.

## Per-process resources

| Configuration / process | PID | Samples | Observed CPU delta | Highest sampled working set | OS process-lifetime peak working set |
| --- | ---: | ---: | ---: | ---: | ---: |
| one worker / api | 32500 | 7 | 31.250 ms | 58.7422 MiB | 58.7422 MiB |
| one worker / worker 1 | 29236 | 7 | 140.625 ms | 59.0195 MiB | 59.0195 MiB |
| one worker / dispatcher | 24680 | 7 | 0.000 ms | 53.5391 MiB | 53.5391 MiB |
| two workers / api | 13236 | 6 | 46.875 ms | 58.7500 MiB | 58.7500 MiB |
| two workers / worker 1 | 41780 | 6 | 62.500 ms | 16.1914 MiB | 16.4336 MiB |
| two workers / worker 2 | 29392 | 6 | 62.500 ms | 16.2734 MiB | 16.7539 MiB |
| two workers / dispatcher | 32308 | 6 | 0.000 ms | 53.4727 MiB | 53.4727 MiB |

CPU is the difference between sampled cumulative user+kernel process counters. Dispatcher counters did not advance between endpoints; zero is an actual coarse observation, not a substituted unavailable value or a claim of zero work. OS lifetime working-set peaks are separate from sampled maxima: both new workers have higher OS lifetime peaks than sampled maxima, demonstrating that sampling can miss peaks. OS peaks from different times are not added into a combined peak.

The target polling delay is 500 ms plus serial observation overhead. Resource checks also occur after uploads and at the initial/terminal observation, so this is not a fixed-rate sampler. One-worker terminal observation included two roughly 500 ms polling gaps; the two-worker run included one. Process CPU excludes startup/teardown outside the sampled endpoints and excludes harness/container/WSL CPU. Pure processor time, pure RabbitMQ queue residence, container/WSL memory and unsampled whole-system peak memory are **UNAVAILABLE**.

## Verified concurrency and output outcomes

Exactly two distinct owned worker processes and two expected RabbitMQ consumer tags were verified before submission, during polling and after terminal observation, while application processes were still alive. Manual ACK and prefetch one were checked. Each worker processed five jobs:

- `bench-abd38557-7767-4d6f-a014-55297db6d19a-1`: 5 jobs.
- `bench-abd38557-7767-4d6f-a014-55297db6d19a-2`: 5 jobs.

Persisted attempt intervals reached concurrency two. There were 6 cross-worker overlapping interval pairs, with a maximum pair overlap of 24.325 ms. These are claimed-running intervals including persistence overhead, not processor-only instrumentation. This establishes actual competing-worker activity rather than assuming concurrency from requested flags.

All ten accepted inputs mapped to unique returned job/input IDs. Every job and attempt succeeded on its first try; no retry, timeout or output-validation failure occurred. All successful thumbnails were downloaded and fully decoded by the harness, then retained files were independently decoded with Pillow. Dimensions, byte sizes, format, job/attempt references and input hashes matched persisted records. All ten generated fixture hashes and output PNG hashes matched the one-worker run. The new jobs produced ten published outbox events.

## Workload hashes and reproducibility

| Fixture | Dimensions | Bytes | SHA-256 (identical in both runs) |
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

Both used Intel Core i7-10700 at 2.90 GHz, 16 logical CPUs, a 16 GB Windows amd64 machine (build 10.0.26200), Go 1.27.0, PostgreSQL 17.11 and RabbitMQ 4.3.6. GOMAXPROCS=1 per application, prefetch one, one API and one dispatcher, the same lease/retry/polling settings, and the same dedicated namespace were retained. Available RAM differed: native initial observations were approximately 5.250 GiB for the baseline and 2.455 GiB for the two-worker run. Both passed the 2 GiB floor, but background conditions were not identical.

The original runtime sessions and full evidence remain local outside Git. Reviewed copies of the seven raw exports for each run are now in [10x1](../benchmarks/v060/10x1) and [10x2](../benchmarks/v060/10x2). Their run IDs are `0679cc9e-73ce-4929-9454-8dee62b182f4` and `abd38557-7767-4d6f-a014-55297db6d19a`.

Each experiment has the seven CSV/JSON exports. Independent audits reproduced timing distributions, throughput, outcomes, resource CPU deltas and memory aggregates from raw observations. The new evidence includes comparison-audit.json, memory-audit.json with every aligned pass, cross-worker-overlap.json, fixture/output copies, a matching source snapshot and the read-only Python verifier scripts. Original artifacts were not rewritten. Secret scanning of all seven new exports passed.

## Interpretation: facts versus hypotheses

Observed facts:

- Recorded workflow throughput increased 75.55% and elapsed time fell 43.04% in this pair.
- Both workers actually processed jobs with overlapping persisted running intervals.
- Mean/p50/p95 job latency decreased, while mean/p50/p95 attempt duration increased.
- Two-worker submission took longer, not less time; uploads remained serialized.
- The completion window used one fewer roughly 500 ms observation delay. The elapsed difference is about 475 ms, close to one nominal polling period.
- Sampled combined memory was lower in this run; that is an observation, not an established memory benefit from adding workers.

Possible explanations and limits:

- Parallel job execution can reduce time spent waiting to be claimed; the observed overlap is consistent with that explanation. These measurements do not isolate its exact causal share.
- Operations lasting roughly 20 ms are short relative to the 500 ms dispatcher and terminal-observation polling delays. Startup phase relative to dispatcher polling and when terminal state is first observed can change the measured window substantially.
- Sequential client/server intake and sequential confirmed publication remain serial stages and can limit visible gains from additional workers.
- Fewer jobs per worker, GC/working-set behavior, lower available RAM, cache state and sampling timing could contribute to the lower working sets. No heap/GC profiler or controlled background-load measurement was collected to distinguish them.
- There is one run per configuration, correlated jobs within each run, no run-to-run variance estimate and no controlled cache or system-load treatment. The result is exploratory, not statistically conclusive or a production scaling guarantee.

## Preservation, scope and next gate

All four owned application processes exited gracefully with no forced termination. No application/build processes remain; the broker returned to zero consumers, ready messages and unacknowledged messages. Existing PostgreSQL/RabbitMQ containers remain healthy and running as found.

Development stayed at migration 7 with 16 jobs, 16 outbox events, four batches, ten batch-image rows and six attempts. Full fingerprints of all five tables, all 20 development storage-file hashes, three private configuration hashes and both named volumes matched before/after. All 258 prior smoke/baseline evidence files and all 12 previous benchmark jobs/events/attempt records were preserved unchanged. The benchmark namespace now contains 22 succeeded jobs and 22 published events. No reset, purge, down migration, deletion, Docker pull/build or machine-setting change occurred.

The only repository file added or changed during checkpoint 1D is docs/benchmark-two-worker-comparison.md. Existing uncommitted checkpoint work remains untouched; new audit/raw/source/fixture files are outside the repository. No production backend, harness metric code, public README or release changed. The memory audit required no correction, so no corrective Go test suite or baseline workload was repeated. Read-only independent metric assertions validated both datasets.

A separately approved, bounded 25-image trial is reasonable after fresh RAM/disk/isolation checks, with at most two workers and the same small fixture policy. The conservative profile image-storage bound remains below the 256 MiB engine budget and observed process memory remained below the 512 MiB sampled abort threshold. Performance and memory for 25 images are **UNVERIFIED**; do not project these numbers or increase resolution/CPU work to chase a larger ratio. No 25-image run is authorized or executed by this checkpoint.

No commit, push, merge or tag was performed. No performance claim was added to the public README.
