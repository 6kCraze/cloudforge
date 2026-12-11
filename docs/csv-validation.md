# CSV validation workflow

CloudForge's second workload is a bounded CSV validation and normalization job. It exercises the existing job table, transactional outbox, confirmed RabbitMQ delivery, worker leases, retries and attempt fencing without changing image processing. The browser view is at `http://localhost:8080/csv` after migration 11 and normal startup.

## Contract

`POST /v1/csv-jobs` accepts a raw `text/csv` body, one `Idempotency-Key` header (1–128 printable ASCII characters), and optional `X-Required-Columns` (comma-separated column names). The source must be nonempty UTF-8, at most 1 MiB, with 1–32 unique headers. At most eight required columns are allowed. A matching replay returns the original job; the same key with different bytes or required columns returns 409. Successful acceptance commits a source record, queued job and unpublished `job.ready` event in one PostgreSQL transaction. A lost response can be retried with the same key.

The worker reads at most 10,000 data records. A UTF-8 byte-order mark, common in spreadsheet exports, is accepted and omitted from the normalized output header. It trims outer whitespace, marks rows with the wrong field count or empty required fields invalid, and prefixes spreadsheet formula-looking values (`=`, `+`, `-`, `@`) in valid output cells with an apostrophe. Invalid rows are described by record number and reason. CSV parsing errors or output-size violations fail the job permanently. A valid job produces two attempt-specific files, each capped at 2 MiB:

- `GET /v1/jobs/{id}/csv/normalized`: valid normalized rows.
- `GET /v1/jobs/{id}/csv/errors`: `record,code` report for invalid rows. Record numbers count CSV records from one, including the header; embedded newlines in quoted cells do not change that count.

Both download routes require a succeeded job and verify the winning attempt's ID, byte count and SHA-256 before serving bytes. `GET /v1/jobs/{id}/attempts` exposes persisted worker attempts, heartbeat/lease timestamps, outcome and retry decision. The UI polls these APIs; it does not estimate state locally.

Storage is local and shared by API and worker under `STORAGE_ROOT/csv`. At most 19 CSV inputs are admitted in this local portfolio version. Each admission reserves worst-case space for its input and both 2 MiB outputs across three attempts, below a 256 MiB CSV allocation. There is no automatic deletion or retention policy yet; once full, intake returns 507 while existing outputs remain readable. This is deliberately conservative for a 16 GB Windows development machine. The source and attempt files are not suitable for a multi-host deployment without shared or object storage.

## Small demonstration

Start the existing PostgreSQL and RabbitMQ containers, migrate the **development** database to version 11 after reviewing and backing it up, then run API, dispatcher and one worker using the normal [development instructions](development.md). The test database migration is separate; `scripts/setup-test-infrastructure.ps1` targets only `cloudforge_test`.

Save this as `sample.csv`:

```csv
id,name
1,Ada
2,
3,Lin
```

Open `/csv`, choose the file and set required column `name`. The resulting job should succeed on one attempt. The normalized file has two data records; the error report identifies the empty name in record 3. Reopen the saved job link to verify that the status and attempt history survive a page reload.

## Verification and limits

Automated checks cover bound and malformed inputs, idempotency, atomic outbox intent, duplicate claims, stale-owner rejection, separate attempt output paths, verified downloads, and real outbox/broker/worker delivery. The distributed integration test uses the isolated `cloudforge_test` database and broker vhost; it does not reset development data.

This is a useful local demonstration, not a multi-tenant CSV service. It has no user authentication, automatic file lifecycle management, or distributed storage. Uploaded content may be sensitive, so use synthetic or public sample data and keep the HTTP and Docker ports bound to loopback unless deploying behind a separately designed security boundary.
