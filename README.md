# CloudForge Processing Studio

A resumable batch image processor built on a Go job engine, PostgreSQL, and RabbitMQ. Start a batch of up to 25 JPEG or PNG images, then generate thumbnails, resize to fit, or convert formats. The Studio shows saved state as uploads and jobs move through the system and lets you download the finished files.

[Run locally](#quick-start-windows) · [Architecture](docs/architecture.md) · [Batch API](docs/processing-studio-batches.md) · [Image operations](docs/processing-studio-image-operations.md) · [Demo walkthrough](docs/studio-demo.md) · [Engineering history](docs/engineering-history.md)

![Processing Studio after resuming and finishing an actual two-image conversion batch](docs/images/studio.jpg)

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

First setup generates local credentials and applies migrations. For an existing database, **review pending migrations and make a backup before running setup or migrate**. Start does not apply migrations; on later runs use `dev.ps1 infra` and `dev.ps1 start`. Stop the foreground app with Ctrl+C and then run `dev.ps1 stop` to stop infrastructure without removing volumes. See the [development guide](docs/development.md).

| Operation | Output |
| --- | --- |
| Thumbnail | PNG fitting within 320 × 320, no upscaling |
| Resize | PNG or JPEG fitting within chosen dimensions of up to 1024 × 1024 |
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

See [test isolation](docs/integration-testing.md) and [GitHub Actions](https://github.com/6kCraze/cloudforge/actions). Throughput and production uptime are not release claims. The older architecture city is illustrative, not live RabbitMQ telemetry.

**Local portfolio scope:** Single machine and shared filesystem, no authentication, no hosted service, and no automatic orphan cleanup. Use only on trusted local networks; see [operational limits](docs/architecture.md#observable-facts-and-honest-limits). Delivery is at least once, not exactly-once execution.
