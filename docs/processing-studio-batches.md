# Processing Studio: durable logical batches (Checkpoint 2A)

This is an additive backend foundation, not a released Processing Studio UI. It supports one immutable thumbnail manifest containing 1–25 items. The original four-image browser/API workflow remains available. No resize, format conversion, hospitality workflow or performance claim is introduced.

Implementation is on local branch `feature/processing-studio-batches`, based on benchmark checkpoint `514e8aae8c46fa2f3b5f15ff2ce83c1dedb93b56`. That checkpoint preserves all benchmark tooling and reports; it was not pushed. `main` and the original `v0.6.0` tag remain unchanged.

## Lifecycle and sources of truth

PostgreSQL remains authoritative. A logical batch is an intake manifest, separate from execution. Each accepted item has one existing `image.thumbnail` job and one initial transactional outbox event. The existing dispatcher, publisher confirms, RabbitMQ delivery, manual ACK, claims, leases, heartbeats, bounded retries, recovery and fenced result writes remain in charge of execution.

```text
Manifest: create -> open -> sealed
                       (only after every item is accepted)

Item: missing -> accepted
        |          (acceptance identity becomes immutable)
        v
      rejected -> accepted
        |___ repeated rejection / corrected upload

Job: queued -> running -> succeeded / failed
                 |
                 +-> retry_wait -> queued (existing bounded retry policy)
```

Jobs may run while other items are missing. `submission_state` is `open` or `sealed`; worker execution never changes it. `processing_state` and counts are derived from current PostgreSQL job rows. An open batch whose current jobs have finished is `awaiting_submission`, with `complete=false`. A sealed batch becomes `succeeded` when every job succeeds, or `finished_with_failures` when all jobs are terminal and at least one failed. While any jobs are queued/running/retrying it is `processing`.

Item counts are disjoint:

- `accepted_items`: committed content, job and initial outbox association.
- `rejected_items`: the most recent content validation failed; the item remains retryable and has no job.
- `missing_items`: no accepted content and no recorded rejection.
- `remaining_items = rejected_items + missing_items`. Sealing requires zero remaining items.

A storage-full or infrastructure failure is not a permanent image rejection. Rejected-item state records the latest validation code, not an upload-attempt history. Upload retries do not increment job attempts; only the established worker retry mechanism does that.

## Schema

Additive Goose migration: `migrations/00008_add_processing_batches.sql`.

`processing_batches` stores the UUID, unique idempotency key, canonical manifest digest, immutable operation/options/expected count, creation time, submission state and optional seal time. `processing_batch_items` stores batch-scoped stable client item UUIDs and ordinal positions, display names, server-generated stable input UUIDs, intake state, rejection code, content digest/metadata and unique accepted-job association.

The migration preserves `batches`, `batch_images`, `jobs`, `job_attempts` and `outbox_events`. Checks, foreign keys, unique constraints and triggers enforce:

- 1–25 expected items and matching complete manifest entry count at commit.
- Unique `(batch_id, item_id)`, `(batch_id, position)`, input IDs and accepted job IDs.
- Immutable operation/options, manifest identity, item IDs/order/names/input IDs and accepted content identity.
- Valid missing/rejected/accepted transitions; rejected entries may be corrected.
- No removal/replacement of an item while its parent manifest survives the transaction.
- Sealing only after all entries are accepted; no unsealing or mutation after sealing.
- An accepted entry must reference a matching thumbnail job and generation-zero ready outbox event at commit.

Parent rows are locked before item rows, consistently across acceptance, rejection and sealing. No PostgreSQL transaction spans a file transfer, image decode or RabbitMQ call. Existing `FOR UPDATE SKIP LOCKED` execution/recovery behavior is unchanged.

The down migration refuses to discard nonempty processing manifests. No down migration was run. Development migration remains **7**; enabling these routes in the development runtime requires separately approved migration 8. The isolated test database was upgraded to **8** using the existing migration command. During review, the manifest-deletion and matching-intent guards were refined with test-only `CREATE OR REPLACE FUNCTION`; the final function definitions and refined behavior were validated without resetting tables or changing migration history.

## API contracts

### Create a manifest

`POST /v1/processing-batches`

Required header: one client-generated `Idempotency-Key` containing 1–128 visible ASCII characters, for example a UUID. JSON body is bounded to 32 KiB. Unknown JSON fields are rejected.

```json
{
  "operation": "image.thumbnail",
  "options": {},
  "items": [
    {"id": "11111111-1111-4111-8111-111111111111", "name": "photo.png"},
    {"id": "22222222-2222-4222-8222-222222222222", "name": "photo.jpg"}
  ]
}
```

Only `image.thumbnail` and empty options are supported. Omitted options canonicalize to `{}`. Expected count is derived from the ordered item list. Item IDs must be distinct canonical UUIDs; names contain 1–200 characters without control characters and are display metadata only. No client filename is used as a storage path.

New creation returns **201** and a summary, with `Location: /v1/processing-batches/{id}`. The same key and canonical manifest returns **200**, with the same batch ID and its current summary. A conflicting valid manifest returns **409**. Differences in item order or names are meaningful; JSON whitespace and object-key ordering are not. Keys are application-wide in this local, unauthenticated application; there is no new tenant/authentication model.

### Upload one item

`PUT /v1/processing-batches/{batch_id}/items/{item_id}/content`

The raw body is one JPEG or PNG, not multipart. Content is sniffed and fully validated; MIME type is not trusted. Limits remain **5 MiB**, **8,000,000 pixels**, and **8192 pixels per dimension**. Thumbnail behavior remains a maximum of 320 pixels per side, preserving aspect ratio without upscaling.

First durable acceptance returns **202** with a bounded item record, including `job_id`. Replaying identical bytes returns **200** with the same association and current job state, including after sealing. Different bytes return **409**, and never overwrite the input or create another job. Exact byte identity uses server-computed SHA-256; visually identical images encoded differently are different content.

Unsupported, malformed, oversized and over-dimension images return **415**, **400**, **413** and **422**, respectively. Validation rejection leaves a correctable manifest item. An unknown batch/item returns **404**. An exhausted storage budget returns **507**, without durable acceptance. A database/commit outcome that cannot be confirmed returns **500** and instructs the client to retrieve/retry the same item. Finalized bytes are retained in that case. `Location` points to the batch's item collection.

### Seal

`POST /v1/processing-batches/{batch_id}/seal`

Returns **409** while any item is missing or rejected. Otherwise seals and returns **200** with a summary. Repeated sealing is safe and returns the current summary. Seal and item acceptance serialize on the same parent row.

### Retrieve a summary

`GET /v1/processing-batches/{batch_id}`

Returns ID, immutable operation/options, timestamps, submission/processing state, `complete`, expected/accepted/rejected/missing/remaining counts, and job counts `queued`, `running`, `retry_wait`, `succeeded`, `failed`. One aggregate SQL statement gives a consistent PostgreSQL snapshot. The response contains no collection of file/job objects. Responses use `Cache-Control: no-store`.

### Page through items

`GET /v1/processing-batches/{batch_id}/items?limit=20&after=...`

Default limit is 20, permitted range 1–25. Results are ordered by immutable manifest position. `next` is an opaque, batch-scoped cursor; pass it unchanged as `after`. Omit `after` for the first page. Malformed/foreign cursors and invalid or repeated query parameters return **400**. Each query fetches at most `limit + 1` rows, never an unbounded job collection.

Items expose ID, ordinal, name, intake state and optional rejection, content metadata and job fields. A succeeded job includes its existing `/v1/jobs/{job_id}/thumbnail` download URL. Server input IDs remain internal. Missing and rejected entries identify exactly what the browser still needs to upload; the browser may discard its connection and resume using only its batch ID and the paginated manifest.

## Upload consistency and transaction boundaries

1. Retrieve the stable item and input IDs from PostgreSQL.
2. Acquire a database session advisory lock shared by all standard API image endpoints. It serializes storage admission and upload decoding across API instances using the same database and storage root. It is **not** a database transaction. A disconnected backend eventually releases it; clients may time out and retry rather than bypass the lock.
3. If finalized bytes already exist, stream the new request through a bounded hash, verify identity and validate the existing file. An accepted item's persisted digest must also match. No new input file or output reservation is created on replay.
4. Otherwise inspect retained storage plus reserved output capacity. Reject insufficient capacity before staging request bytes. Stream at most the input bound to a unique `O_EXCL` staging file, sync, validate dimensions before full decode, and decode one upload at a time.
5. Close and rename into an exclusively created UUID input directory. Existing input paths are never replaced. Release the admission lock.
6. Begin a short transaction; lock the parent and item, re-check state/digest, insert the existing job plus outbox through `insertJob`, and mark the item accepted. All three commit together. Concurrent accepted replays return the same job instead of inserting another.
7. Return the item. A response disconnect does not undo a committed transaction; retrying the same route/bytes retrieves the existing identity.

Crash outcomes:

| Interruption | Next-request behavior |
| --- | --- |
| Before/during staging | Item remains missing/rejected. Ordinary request errors remove only their own staging file; a process crash may leave an unknown staging file that remains charged. |
| After validation, before finalization | No item/job acceptance. Retry uses a new exclusive stage. |
| After exclusive directory creation but before rename | An unexplained/incomplete destination is rejected as a conflict; it is not overwritten or automatically deleted. |
| After finalized file, before commit | Same bytes can reconcile into one atomic item/job/outbox association; different or corrupt bytes conflict. |
| During commit with uncertain outcome | Retain finalized bytes. Retrieve/retry the same item; PostgreSQL decides whether acceptance already happened. |
| After commit, before response | Retry returns the original job; no extra attempt or reservation. |
| API restart | Fresh handler/store/storage handles read the same manifest, content identity and job association from durable state. |

Unknown/orphan files are not automatically deleted. A finalized orphan can therefore reserve space indefinitely; an incomplete directory can require explicit operator inspection. No automatic cleanup, lease-stealing upload sessions or filesystem/database atomic-transaction claim is made. File syncing and rename address process interruption, not an asserted hardware-power-loss guarantee.

## Storage admission

The **256 MiB** application budget is unchanged. The old one-output allowance was insufficient for the existing three-attempt execution policy, so admission now reserves all three bounded **512 KiB** output candidates for each retained input/job. It also coordinates legacy and logical image admission across API instances. The original legacy request/response shape, four-image maximum, image validation and output paths are unchanged; space admission is intentionally more conservative.

The accounting is:

```text
charged = retained input bytes + unrecognized/orphan/legacy-file bytes
        + sum for each retained input:
            max(recorded-generation output/staging bytes,
                max(1, associated job count) * 3 * 512 KiB)

admit only if charged + 5 MiB prospective input + 3 * 512 KiB <= 256 MiB
```

Only output/staging paths belonging to recorded attempt generations and within the output limit consume an existing reservation. Unknown generations, oversized candidates, historical unclassified stages and legacy unfenced files are charged in full. A generation not yet visible in a concurrent accounting snapshot is conservatively unrecognized. Symlinks/nonregular files fail admission rather than escaping the root. Normal output staging now includes input/attempt UUIDs solely for accounting; final attempt-specific output paths and fencing remain unchanged.

Staging and finalized bytes consume the same output allowance; a new worker attempt does not allocate another three-output reservation. File moves and concurrent scans can conservatively overcount transient bytes and reject early, rather than admit beyond the bound. Retained inputs keep unused allowance after terminal completion to cover retained/stale candidates; there is no unsafe automatic reclamation. A same-content replay checks its existing input before new admission, so it still works when the budget is full.

This is logical application storage accounting, not a whole-disk/NTFS allocation quota. It assumes one coherent PostgreSQL namespace and storage root for all cooperating API/worker processes. Manually writing files outside that coordination is not prevented. Retained data, orphan files and outstanding work may prevent 25 maximum-size images from fitting. File count alone never grants capacity.

## Validation and resource policy

Validation uses the existing `cloudforge_test` database/account and RabbitMQ test vhost, fresh temporary storage, small fixtures, one dispatcher and one worker. Two independent API handlers/storage handles are used only for concurrent duplicate/quota requests; no two-worker test is necessary. PNG dimension/pixel rejection uses edited headers, without allocating a large image. Quota fixtures use file length, not large decoded workloads.

The new fixture rejects active jobs, unpublished work or an occupied test queue. It never truncates tables or purges queues. Cleanup deletes only fixture-owned IDs, then compares all seven application-table fingerprints with their pre-test values. Existing disposable CI fixtures were updated only to include the new foreign-key tables in their already-existing reset lists; those reset-based integration suites were not executed during this checkpoint.

Targeted coverage includes 25-item creation/submission, idempotent/conflicting creation, PNG/JPEG content, identical/different/concurrent uploads, rejected-item correction, byte/pixel limits, bounded/foreign-cursor pagination, incomplete and repeated sealing, terminal failure summaries, item/job uniqueness and immutable identities, no transaction during a blocked upload, finalized-file/transaction failure reconciliation, fresh API restart, an actual lost response, concurrent storage rejection, real outbox/broker/worker/download behavior, the legacy four-image workflow, and existing heartbeat/recovery/three-attempt/fencing behavior. Storage unit tests cover reservation consumption across stages/final candidates, unknown orphans, full-budget replay, interrupted streams and incomplete destinations.

Sequential commands (with the existing private test configuration, migration 8 and idle test infrastructure) are:

```powershell
$env:GOMAXPROCS = '2'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
go test -p 1 ./...
go vet -p 1 ./...
. .\scripts\load-test-env.ps1
go test -p 1 -tags=integration ./internal/system -run '^TestProcessingStudio2A' -count=1 -timeout=90s -v
```

Actual results, commands, preservation snapshots and file inventory are retained in the local checkpoint evidence directory. The initial failed integration log is retained: an old thumbnail assertion required the fixture worker name `v4-worker`; the fixture mismatch was corrected without changing product behavior. Final results are recorded separately rather than overwriting that log.

Final sequential results on October 29, 2026 (America/New_York):

| Check | Result |
| --- | --- |
| `go test -p 1 ./...` | PASS; unchanged packages may use Go's test cache. |
| `go vet -p 1 ./...` | PASS. |
| Targeted `TestProcessingStudio2A` integration tests, `-count=1` | PASS; 11 backend subtests plus the recovery/fencing test. |
| Focused final matching-intent constraint test | PASS; missing and mismatched outbox payloads both fail to commit. |
| Real broker acknowledgements in the full backend integration test | 38 successful ACK calls; includes deliberately failed-terminal delivery and four legacy images. |
| `go vet -p 1 -tags=integration ./internal/system ./internal/jobs ./internal/dispatcher ./internal/worker` | PASS; no reset-based fixtures executed. |
| Targeted concurrent HTTP tests with `-race` | UNAVAILABLE: `CGO_ENABLED=0`, no C compiler on PATH; Go refused to start race execution. No compiler was installed. |

The ordinary concurrent duplicate/quota tests did execute and pass; race-detector coverage is not claimed. Restart coverage uses new HTTP server/store/storage handles over durable PostgreSQL/filesystem state, rather than a killed external API executable.

Full process-kill/power-loss injection at every filesystem boundary, cross-machine filesystems, hostile external file modifications and sustained large-image load are **not verified** here. Existing attempt-specific output and fencing unit coverage is retained; this checkpoint does not claim a new reliability release or measured performance improvement.

## Next gate

The API foundation is intended for a subsequent Processing Studio frontend checkpoint after review. No new dashboard is implemented. Development data and uploads must remain untouched, and development migration 8 still needs separate approval. No feature commit, push, merge or release tag is part of this checkpoint.

## Checkpoint file inventory

These 19 feature files are uncommitted. No reset-based test fixture was executed.

| File | Purpose |
| --- | --- |
| `docs/processing-studio-batches.md` | Backend contracts, accounting, validation and limitations |
| `migrations/00008_add_processing_batches.sql` | Two additive tables and invariant triggers |
| `internal/httpapi/api.go` | Register additive routes |
| `internal/httpapi/batches.go` | Context-aware legacy batch intake |
| `internal/httpapi/images.go` | Wire shared admission and processing store |
| `internal/httpapi/processing.go` | Five Processing Studio handlers |
| `internal/images/storage.go` | Context-aware shared input storage |
| `internal/images/admission.go` | Stable content identity, admission and reconciliation |
| `internal/images/admission_test.go` | Storage/admission boundary tests |
| `internal/images/processor.go` | Accountable staging filename; final paths unchanged |
| `internal/jobs/processing_model.go` | Manifest, summary, item and cursor contracts |
| `internal/jobs/processing_store.go` | Transactional persistence and admission lock |
| `internal/jobs/processing_test.go` | Manifest/cursor/summary unit coverage |
| `internal/system/processing_batches_integration_test.go` | Scoped real integration and recovery tests |
| `internal/jobs/store_integration_test.go` | Existing CI fixture reset list: new FK tables |
| `internal/dispatcher/dispatcher_integration_test.go` | Existing CI fixture reset lists: new FK tables |
| `internal/worker/worker_integration_test.go` | Existing CI fixture reset lists: new FK tables |
| `internal/system/v2_integration_test.go` | Existing CI fixture reset lists: new FK tables |
| `internal/system/v3_multi_worker_integration_test.go` | Existing CI fixture reset lists: new FK tables |
