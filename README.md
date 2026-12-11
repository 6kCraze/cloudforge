# CloudForge Processing Studio

A local distributed job processor built with Go, PostgreSQL and RabbitMQ. Its image Studio handles resumable batches of up to 25 JPEG or PNG files for thumbnails, resizing and conversion. A second, bounded CSV workflow validates required fields and produces downloadable normalized rows and error reports. Both workloads use durable jobs, transactional messaging, concurrent workers, leases, bounded retries and attempt-fenced outputs.

[Run locally](#quick-start-windows) Â· [Architecture](docs/architecture.md) Â· [Batch API](docs/processing-studio-batches.md) Â· [CSV workflow](docs/csv-validation.md) Â· [Evidence matrix](docs/evidence-matrix.md) Â· [Security scope](docs/security-boundaries.md) Â· [Engineering history](docs/engineering-history.md)

![Processing Studio after resuming and finishing an actual two-image conversion batch](docs/images/studio.jpg)

## 60-second development demo

[![Watch the captioned CloudForge demo](docs/images/demo-preview.png)](docs/media/cloudforge-demo-captioned.mp4)

[Watch or download the video](docs/media/cloudforge-demo-captioned.mp4). This captioned, silent preview shows the current development build, including the local visual redesign and CSV workflow; it is not a claim about the v0.6.0 release. See [media provenance and licensing review](docs/media/README.md).

## What makes this more than an image converter?

- **Resume without starting over.** The server records the manifest and each accepted file separately. Reopen a saved batch link to upload only the missing files.
- **A lost response doesn't mean duplicate work.** An identical manifest key or file replay resolves to the original request. Each accepted file gets one job and its initial outbox event in the same database transaction.
- **Recover from a failed worker.** A lease and a bounded retry budget let the system recover abandoned attempts. A stale attempt cannot commit or overwrite a newer attempt's accepted result.

## Quick start (Windows)

Prerequisites: Git, [Go matching go.mod](go.mod), Docker Desktop with Linux containers, and PowerShell. Node.js is only needed for developer checks.

```powershell
git clone https://github.com/6kCraze/cloudforge.git
cd cloudforge
.\scripts\dev.ps1 setup -PullImages
.\scripts\dev.ps1 start
```

Use **[localhost:8080/studio](http://localhost:8080/studio)**. Start with the [included sample images](samples/README.md). Choose an operation, select or drop the files, and use the batch link to reopen progress. The original small-batch interface is still available from **Legacy workspace**.

For the second workload, open **[localhost:8080/csv](http://localhost:8080/csv)** and submit a small UTF-8 CSV. See the [CSV contract and example](docs/csv-validation.md). This feature requires schema migration 11; running an older development database will leave CSV intake unavailable until it is safely upgraded.

First setup generates local credentials and applies migrations. For an existing database, **review pending migrations and make a backup before running setup or migrate**. Start does not apply migrations; on later runs use `dev.ps1 infra` and `dev.ps1 start`. Stop the foreground app with Ctrl+C and then run `dev.ps1 stop` to stop infrastructure without removing volumes. See the [development guide](docs/development.md).

| Operation | Output |
| --- | --- |
| Thumbnail | PNG fitting within 320 Ã— 320, no upscaling |
| Resize | PNG or JPEG fitting within chosen dimensions of up to 1024 Ã— 1024 |
| Convert | PNG or JPEG, preserving source dimensions up to 2 MP and 2048 px per side |

Input limit: 5 MiB per file. Storage admission has a conservative 256 MiB budget, including retained inputs and attempt allowances, so not every possible 25-file batch fits. JPEG quality and the background for transparent pixels are configurable. Details and error boundaries are in the [image operations guide](docs/processing-studio-image-operations.md).

## Architecture

![CloudForge system design](docs/images/architecture.svg)

PostgreSQL owns job state and the winning output reference. The outbox dispatcher publishes confirmed work notifications to RabbitMQ; Go workers claim those jobs in PostgreSQL and acknowledge broker deliveries after a durable decision. Workers use attempt-specific output paths. If a process dies after publish but before marking the outbox row, the event can be delivered again; the worker claim guards ownership and the attempt ID guards the result.

## Verification

```powershell
.\scripts\test.ps1
# With isolated test credentials and the normal app stopped:
.\scripts\setup-test-infrastructure.ps1
.\scripts\test.ps1 -Integration
```

See [test isolation](docs/integration-testing.md), [GitHub Actions](https://github.com/6kCraze/cloudforge/actions), the [historical v0.6.0 benchmark evidence](docs/benchmarks.md), and the [separate current Studio comparison](docs/studio-10-image-comparison.md). The 10- and 25-image historical measurements are single-run baselines, not current Studio performance or statistically established scaling. Production uptime is not a release claim. The older architecture city is illustrative, not live RabbitMQ telemetry.

In the historical v0.6.0 25-image experiment, both configurations completed **25/25 jobs** with verified outputs. One worker recorded **20.01 successful jobs/s** and two workers **19.51 successful jobs/s** under the upload-inclusive timing boundary; two workers reduced mean persisted job latency from **534.9 ms** to **263.9 ms**. These are one-run observations, including an unfavorable throughput result, not a general scaling claim. [Read the full method, chart and raw files](docs/benchmark-25-image-comparison.md).

In a separate current Studio 10-image native-batch experiment, three sequential runs per configuration completed **60/60 jobs** without retries. Median observed throughput was **31.42 jobs/s** with one worker and **39.61 jobs/s** with two; the small predefined comparison gate passed. This in-process test is not directly comparable to v0.6.0, and the result is limited to this workload and machine. [See the chart, protocol, raw JSON and caveats](docs/studio-10-image-comparison.md).

**Local portfolio scope:** Single machine and shared filesystem, no authentication, no hosted service, and no automatic orphan cleanup. HTTP, PostgreSQL and RabbitMQ ports bind to loopback by default. See [operational limits](docs/architecture.md#observable-facts-and-honest-limits). Delivery is at least once, not exactly-once execution.
