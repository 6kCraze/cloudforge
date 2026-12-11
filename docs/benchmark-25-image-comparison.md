# Checkpoint 1E: controlled 25-image comparison

**PASS: exactly two authorized experiments ran on October 29, 2026 (America/New_York).** Each processed 25 small images once, first with one worker and then with two after independent validation and fresh safety checks. All 50 jobs and outputs passed. No repeats, 50/100-image campaigns, recovery scenarios or other workloads ran. Earlier ten-image results were read from preserved artifacts.

Two workers reduced mean persisted latency by **50.6658%** in the 25-image pair, but observed upload-inclusive throughput was **2.5198% lower**. The larger campaign therefore did **not** reproduce the ten-image throughput benefit. Repeatability and statistically established scaling remain **UNVERIFIED**.

![Measured throughput and persisted job latency for four configurations](images/benchmark-25-image-comparison.png)

## Commands and provenance

These are the two commands executed, sequentially. They create workloads; do not rerun them as a documentation check.

```powershell
.\scripts\benchmark.ps1 -Profile v060-thumbnail -Images 25 -Workers 1 -Repeat 1 -TimeoutSeconds 120 -Run
# Only after the first run passed validation and fresh resource/isolation gates:
.\scripts\benchmark.ps1 -Profile v060-thumbnail -Images 25 -Workers 2 -Repeat 1 -TimeoutSeconds 120 -Run
```

- Branch: `feature/processing-studio-benchmarks`.
- Harness HEAD and unchanged `main`: `ea0639e9e4dd281d5218784871ebe78b789dbfe4`. Harness work remains uncommitted; Git HEAD alone is not its full source identity.
- Engine: release `v0.6.0`, commit `c28942c02eae650466799ed840db98ebae552af3`. Tag object remains `c895865427994c9a3bb92632c1fc5f3a1708171f`.
- All four executed harness-source SHA-256 values match: `fab38eced99334ccf83343e67927f53a3cdcc80111afd3493666724f5291f30c`. Exact source snapshots are retained with each run. Every new engine extraction matched all 69 Git source blobs; recorded API/dispatcher/worker binary hashes were checked against the executed binaries.
- Unchanged four-image API: **4 + 4 + 4 + 4 + 4 + 4 + 1**, seven serialized requests and seven independent durable batches. This is a 25-image benchmark campaign, not an implemented 25-image logical batch feature.

## Four-configuration observations

| Metric | 10 images / 1 worker | 10 images / 2 workers | 25 images / 1 worker | 25 images / 2 workers |
| --- | ---: | ---: | ---: | ---: |
| Accepted / succeeded | 10 / 10 | 10 / 10 | 25 / 25 | 25 / 25 |
| Failed / retried / timed out | 0 / 0 / 0 | 0 / 0 / 0 | 0 / 0 / 0 | 0 / 0 / 0 |
| Upload-inclusive elapsed (ms) | 1104.4413 | 629.1356 | 1249.1345 | 1281.4239 |
| Successful jobs/second | 9.054352 | 15.894825 | 20.013858 | 19.509547 |
| Mean / median / p95 job latency (ms) | 470.6103 / 470.2920 / 541.7500 | 368.0677 / 366.0520 / 396.9960 | 534.9343 / 530.8270 / 717.6630 | 263.9056 / 205.8870 / 527.5650 |
| Mean / median / p95 attempt duration (ms) | 19.0633 / 19.7865 / 25.5710 | 21.5333 / 21.7340 / 31.9160 | 19.5651 / 20.0930 / 25.4020 | 20.3793 / 20.5960 / 28.2000 |
| Combined within-pass sampled peak (MiB) | 171.3008 | 144.6875 | 172.5898 | 146.1797 |
| Sum of observed process CPU deltas (ms) | 171.875 | 171.875 | 421.875 | 546.875 |
| Resource observations / passes | 21 / 7 | 24 / 6 | 33 / 11 | 44 / 11 |
| Actual consumers / worker processes | 1 / 1 | 2 / 2 | 1 / 1 | 2 / 2 |
| Maximum overlapping running-attempt intervals | 1 | 2 | 1 | 2 |
| Input / output / total logical bytes | 131,489 / 676,509 / 807,998 | 131,489 / 676,509 / 807,998 | 334,136 / 1,660,022 / 1,994,158 | 334,136 / 1,660,022 / 1,994,158 |
| First upload start to last response (ms) | 84.9359 | 104.7222 | 228.0029 | 255.5280 |
| Submission phase end, including resource check (ms) | 87.6036 | 106.8355 | 230.1305 | 258.1125 |
| PostgreSQL first creation to last completion (ms) | 600.350 | 461.612 | 920.602 | 757.178 |

The submission-phase endpoint includes the final resource check; it differs from the last accepted HTTP response. The earlier 1D report's 87.6036/106.8355 ms values correspond to that submission-phase endpoint. Both boundaries are distinguished above; original evidence is preserved.

Ratios compare worker configurations **within the same image count**:

| Campaign | Two-worker / one-worker throughput | Observed throughput change | Observed elapsed change |
| --- | ---: | ---: | ---: |
| 10 images | 1.755490072x | +75.5490% | -43.0358% |
| 25 images | 0.974801937x | -2.5198% | +2.5849% |

These are single-run ratios, with no confidence intervals. Ten-image and 25-image throughput values are not interchangeable capacity claims.

## Interpretation: observations and hypotheses

**Measured facts:** At 25 images, mean latency decreased from 534.9343 to 263.9056 ms; median decreased from 530.827 to 205.887 ms and p95 from 717.663 to 527.565 ms. Mean attempt duration increased slightly, from 19.5651 to 20.3793 ms. Two-worker assignment was 12/13 jobs, with 21 positive cross-worker interval intersections, maximum 20.367 ms, and maximum concurrency two. These are persisted claim-to-completion intervals, not isolated CPU transform intervals. One worker handled all 25 jobs in its run.

The PostgreSQL first-creation-to-last-completion span decreased from 920.602 to 757.178 ms. This uses only the PostgreSQL clock and excludes client intake before creation and later observation. It is supplementary evidence, not a replacement throughput denominator.

The harness's last three sampling passes were at 234.7929, 741.5016 and 1249.1345 ms with one worker, and 263.4671, 773.2252 and 1281.4239 ms with two. Both needed two approximately 500 ms waits after submissions. Their measured workflow windows consequently differ by only 32.2894 ms even though persisted job latency differs substantially. The two-worker uploads also took 27.5251 ms longer from first call through last response.

**Hypotheses, not established bottlenecks:** Completion-observation quantization and upload/dispatcher polling phase can mask a processing improvement in these short workflows. The unchanged dispatcher sleeps 500 ms when no unpublished events exist, and serial publishing waits for confirms. The API serially validates and persists small inputs; the worker performs short transforms. With two workers, later submitted batches may miss an earlier dispatch cycle. These costs plausibly dominate different parts of this campaign, but current data cannot isolate an API, broker, disk or worker capacity ceiling. Claiming either API saturation or worker saturation would require additional instrumentation or controlled repetitions.

As the workload grew, mean persisted latency increased for one worker (470.6103 to 534.9343 ms) but decreased for two (368.0677 to 263.9056 ms). This non-monotonic pattern reinforces the sensitivity to dispatch/observation phase and uncontrolled background/cache conditions. It does not establish a general latency law. Lower sampled memory with two workers is an observation about these process runs, not evidence that adding workers saves RAM.

## Timing and calculation definitions

- Workflow elapsed is monotonic time from before the first fixture upload through observing all jobs terminal, including serialized multipart intake, API validation, outbox/delivery, processing and polling/query overhead. Fixture generation, compilation, service startup, subsequent output validation/downloads and teardown are excluded. Resource checks and intermediate manifest writes are included.
- Throughput = successful jobs / (elapsed milliseconds / 1000). For the new pair: `25 / 1.2491345 = 20.013857595`, `25 / 1.2814239 = 19.509547153`; ratio `19.509547153 / 20.013857595 = 0.974801937`.
- Job latency = PostgreSQL `completed_at - created_at`; attempt duration = persisted attempt `completed_at - started_at`. Means use every observed value, medians average the middle two for even samples, and p95 uses sorted rank `ceil(0.95*n)`: rank 10 at n=10, rank 24 at n=25. Per-job samples share a campaign and are not independent replicated campaigns.
- Initial creation-to-claim wait includes outbox scheduling and delivery. Pure RabbitMQ queue residence and pure processor/transform time are **UNAVAILABLE**. Persisted outbox creation-to-publication-marker statistics are retained in the audit, but the marker follows confirmation and is not the exact broker ingress timestamp.

## Process resources and sampling

| Configuration / process | PID | Samples | CPU delta (ms) | Sampled maximum (MiB) | OS lifetime peak (MiB) |
| --- | ---: | ---: | ---: | ---: | ---: |
| 10x1 / api | 32500 | 7 | 31.250 | 58.7422 | 58.7422 |
| 10x1 / worker 1 | 29236 | 7 | 140.625 | 59.0195 | 59.0195 |
| 10x1 / dispatcher | 24680 | 7 | 0.000 | 53.5391 | 53.5391 |
| 10x2 / api | 13236 | 6 | 46.875 | 58.7500 | 58.7500 |
| 10x2 / worker 1 | 41780 | 6 | 62.500 | 16.1914 | 16.4336 |
| 10x2 / worker 2 | 29392 | 6 | 62.500 | 16.2734 | 16.7539 |
| 10x2 / dispatcher | 32308 | 6 | 0.000 | 53.4727 | 53.4727 |
| 25x1 / api | 2640 | 11 | 93.750 | 60.0117 | 60.0117 |
| 25x1 / worker 1 | 15428 | 11 | 328.125 | 58.9883 | 58.9883 |
| 25x1 / dispatcher | 25544 | 11 | 0.000 | 53.5898 | 53.5898 |
| 25x2 / api | 34596 | 11 | 140.625 | 59.9297 | 59.9297 |
| 25x2 / worker 1 | 25140 | 11 | 218.750 | 16.7305 | 17.2617 |
| 25x2 / worker 2 | 26884 | 11 | 187.500 | 16.7734 | 16.8047 |
| 25x2 / dispatcher | 26252 | 11 | 0.000 | 53.5273 | 53.5273 |

Windows native counters provide cumulative user+kernel CPU and process working sets. CPU deltas are last minus first observed counters, not processor-only work; zero dispatcher deltas are actual coarse observations, not missing values replaced by zero. CPU counters have finite resolution. Startup/teardown outside the sampled endpoints, harness, PostgreSQL/RabbitMQ and WSL CPU are excluded. No whole-system CPU saturation conclusion is inferred.

The combined sampled metric is `max(sum(working_set_bytes across one complete sampling pass))`. Process identity/order and complete groups of three/four were checked; independently located maxima were not added. Calls within a pass are sequential, not atomic; all recorded within-pass spreads in these artifacts are zero at the available clock resolution. Shared pages may be counted per process. OS lifetime peaks are reported separately and are never added as a simultaneous total. New two-worker OS peaks exceed sampled worker maxima, confirming that sampling can miss spikes.

Checks occur before submission, after each upload and during observation, with a target 500 ms polling wait plus serial overhead. This is not fixed-frequency sampling. Complete pass-by-pass sums are retained in each new `overlap-and-resource-audit.json` and the four-configuration audit. Whole-system/container/WSL peak RAM, continuous minimum available RAM and unsampled peaks are **UNAVAILABLE**.

## Environment, isolation and safety

Windows `10.0.26200`, amd64; Intel(R) Core(TM) i7-10700 CPU @ 2.90GHz; 16 logical CPUs; 17,083,887,616 bytes physical RAM (16 GB class). `go version go1.27.0 windows/amd64`; PostgreSQL 17.11; RabbitMQ 4.3.6. All four environment exports match apart from available RAM/free disk, with unchanged non-secret settings. Background applications, caches and scheduling were not controlled.

The restricted `cloudforge_benchmark` PostgreSQL role/database and RabbitMQ account/vhost were verified; development and integration-test targets were rejected. The role has no superuser, database/role creation, replication, bypass-RLS or inherited role memberships. The account can see only its benchmark vhost. Fresh per-run storage, loopback client connections, harness-owned process identity and an idle namespace were checked. Isolation is not a security sandbox: the pinned API retains its existing all-interface listener on a temporary port; runtime bindings were not changed.

One API, one dispatcher and one/two workers ran; manual ACK/prefetch one and one `GOMAXPROCS` per application were unchanged. Harness launcher/builds are bounded to `GOMAXPROCS=2`, `-p 1`, local toolchain and cached dependencies. No network dependency downloads, Docker pulls/builds or Docker/WSL changes were made. Both stages used the existing 120-second workload timeout, 3-second HTTP timeout, 30-second startup bound, 30-second lease, 5-second heartbeat, three-attempt policy and 5-second confirm timeout. No retries occurred.

Safety floors were 2 GiB available RAM and 1 GiB temporary disk; a combined owned-process working set over 512 MiB aborts the run. Existing guards checked resources throughout each workflow and neither aborted. These are sampled safeguards, not proof that every instantaneous system value stayed inside a limit.

| Safety snapshot | Available RAM (GiB) | Temporary free disk (GiB) | Application/build processes | Consumers / ready / unacknowledged |
| --- | ---: | ---: | ---: | --- |
| before | 3.5417 | 215.609 | 0 | 0 / 0 / 0 |
| mid | 3.4044 | 215.332 | 0 | 0 / 0 / 0 |
| after | 3.5464 | 215.284 | 0 | 0 / 0 / 0 |

Both new runs exited all owned processes gracefully (three, then four); forced termination was unnecessary. No unrelated processes were stopped. Existing PostgreSQL/RabbitMQ containers were healthy and running before execution and remain idle and running afterward, with their persistent volumes preserved.

## Fixtures and output validation

All 25 fixtures matched by ordered name, format, dimensions, bytes and SHA-256 between the new runs. The first ten exactly matched both earlier campaigns. Fixed generated patterns alternate PNG and JPEG; no user images were used. Maximum dimensions are 448 x 288 pixels, each fixture is below 256 KiB, and JPEG quality is 82. Outputs fit within 320 pixels while preserving aspect ratio.

Every job mapped uniquely to a submitted fixture and durable batch, had exactly one succeeded attempt, and returned metadata for its own winning attempt. The harness downloaded and fully decoded every PNG; an independent Pillow audit re-opened all 50 stored outputs, verified decoding, expected dimensions, exact byte count, output/job/attempt identity and stored input hashes. All 25 matching output hashes are identical between configurations, and the first ten match the earlier outputs. Both runs used 334,136 input bytes + 1,660,022 output bytes = 1,994,158 logical image bytes; staging was empty. This excludes fixtures duplicated for audit, binaries, database storage and filesystem allocation overhead.

| Fixture | Format | Dimensions | Bytes | SHA-256 |
| --- | --- | --- | ---: | --- |
| fixture-01.png | png | 320 x 240 | 4991 | `9396fd38cb10db2a38aa04db3b0a9f35ef874a73cc99c1c90278ecdb4fb2616a` |
| fixture-02.jpg | jpeg | 384 x 288 | 20406 | `7264f2e073ee438f6a5f5d02aaf482cafa4c6d0a06d755a53e3a47297817d0bf` |
| fixture-03.png | png | 448 x 240 | 6715 | `29ddd6bced0b83f4083facfd6a5bb2962740a4239c80ee814262152e4e9e4812` |
| fixture-04.jpg | jpeg | 320 x 288 | 17297 | `f721c9e8ca4d23e013ed94ff22e7b9bf903bae26176c6fd1adc48dd824d2b4b0` |
| fixture-05.png | png | 384 x 240 | 6128 | `f45618dcb0adfb372430bfefbe483e6bc118f4e4158f852ca1d572af3105e56c` |
| fixture-06.jpg | jpeg | 448 x 288 | 24847 | `90cce9aadb59dfcdb9960ca2fce33de047d6a98829d0316369e4869c3474eff2` |
| fixture-07.png | png | 320 x 240 | 5607 | `8a7d42b09b0bdc5b49c9d961b2271a1701c48aad698b78e91294088c677b0002` |
| fixture-08.jpg | jpeg | 384 x 288 | 21373 | `4fb620ee4263a5525cf8b45c526b66e3786a517bb1df4df60ee9ac0ec06b1f56` |
| fixture-09.png | png | 448 x 240 | 6276 | `b4771deb09dbecd69b7f3a8f0f177b8e659d6dc11171f9cdcba5fdfb30297f17` |
| fixture-10.jpg | jpeg | 320 x 288 | 17849 | `5ec8242dbb070aa41e353d112c62791e7374593a055e271fa4cbd67a8ef3f346` |
| fixture-11.png | png | 384 x 240 | 6304 | `69a0b3ab1dc8d2cb6f50a3d93aa9a690550b5a96f008648a64e9fbbfa3f47f1c` |
| fixture-12.jpg | jpeg | 448 x 288 | 25217 | `dd157d248b945d2401c38ad24e81ed8cbf613949431d1cf59dc5952ae4ad2878` |
| fixture-13.png | png | 320 x 240 | 5550 | `2607e853a7f78c27e08fc4809f80015d59459ff40805a35f74e38dfeb23f6de1` |
| fixture-14.jpg | jpeg | 384 x 288 | 22015 | `5ee91759e05be1950a220dd98f806739c73622e4eda11c3dc813624746d4d1c8` |
| fixture-15.png | png | 448 x 240 | 6879 | `e8ef9cdf455b7165acdb9792f83bf4e900eac091419416523f21edc86ecbd66e` |
| fixture-16.jpg | jpeg | 320 x 288 | 18275 | `d26f720b9ed6a55e73cbba3b501f5a5cb52c1cede66251cba719ac05f5c3f016` |
| fixture-17.png | png | 384 x 240 | 5674 | `e7e1fea247597b6ce3d5140bfcb14763b66d642a2651340a3870d1f4dc0b815d` |
| fixture-18.jpg | jpeg | 448 x 288 | 24718 | `1ba56469ef3ca30d4b930d524cf98c3dc50b59a06bd471c2364b18f4243f94e7` |
| fixture-19.png | png | 320 x 240 | 5654 | `c328f039986937782ba61546d54a08071ba452602531a01eb907f03b48945fc2` |
| fixture-20.jpg | jpeg | 384 x 288 | 21486 | `a52951eb50c2a64ea9e09f64e18edb0b02a52b05fee26e9d21d0db8d7c93d586` |
| fixture-21.png | png | 448 x 240 | 6642 | `a83984f669b9d716cd413fdf6e3e1d51d43d2e29077fbfb62e01192bb3830bc7` |
| fixture-22.jpg | jpeg | 320 x 288 | 18302 | `7131dbe3ec4ee4c91b848d9e6e21a366bccf942cfaad4f0736c892c3de3177d6` |
| fixture-23.png | png | 384 x 240 | 6284 | `73b2d5c806002dcf1c4abfd1ba27cb14ae57c1bf23c649aaca992e5c9d73f2a4` |
| fixture-24.jpg | jpeg | 448 x 288 | 24409 | `cd74bae877de78bf59d72ab11afdd00841204334c2f2e477ed5727c0e6c3ee0e` |
| fixture-25.png | png | 320 x 240 | 5238 | `a5bfe5efef3083f109010d3dd77c5a130309ef5527196a7ec84c6d38ef3ee940` |

## Evidence and reproduction

The original evidence root remains local outside Git. Reviewed copies of all four runs' seven raw exports are now in [benchmarks/v060](../benchmarks/v060/README.md); private configuration, uploaded files and local logs remain outside the repository.

| Configuration | Run ID | Preserved raw artifact directory |
| --- | --- | --- |
| 10x1 | `0679cc9e-73ce-4929-9454-8dee62b182f4` | Local 1C evidence, `raw-artifacts/` |
| 10x2 | `abd38557-7767-4d6f-a014-55297db6d19a` | Local 1D evidence, `raw-artifacts/` |
| 25x1 | `823deac7-e903-4210-ae80-d78c9615812a` | Local 1E evidence, `one-worker/raw-artifacts/` |
| 25x2 | `056db3d1-063f-4c86-826f-7ef7067ab086` | Local 1E evidence, `two-worker/raw-artifacts/` |

Each `raw-artifacts/` contains exactly seven exports: `environment.json`, `fixtures.json`, `run-manifest.json`, `jobs.csv`, `attempts.csv`, `resources.csv`, `summary.json`. New run directories also retain fixture copies, verified thumbnails, source snapshots, independent audit JSON and overlap/resource audits. Console logs and before/mid/after preservation snapshots are at the new evidence root. Original temporary session paths are recorded in the logs; their `private/` directories contain credentials and must not be published or copied with shareable exports.

Independent audits reproduced all four throughput values, job/attempt median and p95 values, newly reported means, process CPU deltas, sampled maxima, complete aligned pass sums, overlap and storage calculations from raw rows. Each new run's seven exports passed actual-password and connection-URL checks. At the time of this historical checkpoint, no raw data was added to Git; the reviewed exports were copied later for this portfolio work.

To recompute the comparison without creating jobs or starting application processes, run the retained read-only-input audit with the already available bundled Python (it rewrites only its derived audit JSON):

```powershell
python <retained-evidence>/compare-four.py
```

The per-run `audit-25.py` additionally checks the retained session binaries, source blobs, stored inputs and thumbnails against each manifest, and copies shareable evidence into a fresh destination. `write-report.py` reproduces this table/chart from the audit; Pillow was already available, so no plotting dependency was installed. No full Go regression suites or stress tests were needed for this evidence/documentation-only checkpoint.

## Preservation and completion

**PASS:** all 324 files in the earlier 1B/1C/1D evidence roots retained identical hashes and lengths. Development migration 7 and all row fingerprints were unchanged: 16 jobs, 16 outbox rows, 6 attempts, 4 batches and 10 batch-image rows. The original 20 stored development files, three private environment configurations and both named Docker volumes were preserved. All previous 22 benchmark jobs/outbox events/attempts remained unchanged. The first 25 new rows remained unchanged during the second run. The benchmark namespace now retains 72 succeeded jobs, 72 published outbox events and 72 attempts, with no pending work or consumers.

**PASS:** production API, worker, dispatcher, reliability logic, processors, migrations, browser UI and public README were not changed. No commits, pushes, merges or tags were created; `main` and `v0.6.0` remain untouched. This checkpoint adds only this report and its measured chart; the earlier uncommitted benchmark-tooling files remain present.

**UNVERIFIED:** repeatability, statistical scaling, production throughput, large-image behavior, larger logical batches and sustained resource behavior. The new observations do not support a general two-worker throughput improvement or a capacity ceiling claim.

## Recommendation

Proceed, after review, to a separately approved Processing Studio feature checkpoint. The current engine correctly processed these small campaigns; the four-image HTTP batch limit remains unchanged. There is enough exploratory evidence to prioritize product functionality, not enough to publish a scaling claim.

Before future public performance claims, obtain explicit approval for repeated configurations in alternating/counterbalanced order with the same fixture manifest, idle namespace and stable resource gates. Use multiple independent campaign repetitions, report variation, and add finer terminal-observation and outbox/worker timing instrumentation if timing remains dominated by polling. Specify the repetition budget before execution. Do not infer a sample-size requirement or extrapolate to 50/100 images from these four observations. No additional repetitions or feature implementation were performed here.
