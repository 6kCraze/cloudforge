# Processing Studio: image operations

Thumbnails, resize, and JPEG/PNG conversion share the [durable batch API](processing-studio-batches.md), PostgreSQL jobs and attempts, transactional outbox, RabbitMQ dispatcher, and manual-ACK workers.

## Supported operations

| Operation | Options | Source limits | Output limits |
| --- | --- | --- | --- |
| `image.thumbnail` | `{}` (unchanged) | 5 MiB; 8,000,000 pixels; 8192 per dimension | PNG; fit within 320 x 320 without upscaling; 512 KiB per attempt |
| `image.resize` | Required `width`, `height`, `output_format`; optional `allow_upscale`; JPEG encoding options below | Same source limits as thumbnail | Fit within requested 1–1024 bounds per dimension; at most 1,048,576 output pixels; PNG/JPEG; 2 MiB per attempt |
| `image.convert` | Required `output_format`; JPEG encoding options below | 5 MiB; **2,000,000 pixels and 2048 per dimension**, checked from the header before full decoding | Preserve source dimensions; PNG/JPEG; 2 MiB per attempt |

No crop, stretch, chained operations, WebP, PDF, OCR or AI processing is supported. Byte limits and pixel/dimension limits apply together. A header with excessive dimensions is rejected before allocating its pixel buffer. Conversion does not silently resize an oversized source: choose a resize batch instead.

### Resize

```json
{
  "operation": "image.resize",
  "options": {
    "width": 800,
    "height": 800,
    "output_format": "png",
    "allow_upscale": false
  },
  "items": [
    {"id": "11111111-1111-4111-8111-111111111111", "name": "photo.jpg"}
  ]
}
```

`width` and `height` are positive integer bounding dimensions, never a request to stretch the image. For 1600 x 1200 within 800 x 800, the output is 800 x 600. Integer fitting rounds down with a minimum of one pixel, so very narrow images remain valid. `allow_upscale` defaults to `false`; `true` is supported within the same strict 1024 x 1024 bounds. A small image is otherwise retained at its original dimensions.

`output_format` is explicitly `png` or `jpeg`. JPEG output may also set `quality` and `background`. Resizing uses the existing bounded ApproxBiLinear scaler. It is not a promise of bit-identical pixels when scaling or JPEG encoding is requested.

### Conversion and JPEG encoding

```json
{
  "operation": "image.convert",
  "options": {
    "output_format": "jpeg",
    "quality": 85,
    "background": "#ffffff"
  },
  "items": [
    {"id": "22222222-2222-4222-8222-222222222222", "name": "transparent.png"}
  ]
}
```

All four source/output pairs are supported: JPEG→PNG, PNG→JPEG, JPEG→JPEG and PNG→PNG. Conversion decodes and re-encodes the image without changing dimensions. JPEG→JPEG can normalize quality; PNG→PNG standardizes encoding while preserving pixel alpha. This is not metadata-preserving archival conversion.

JPEG `quality` is an integer **1–100**, default **85**. `background` is opaque `#RRGGBB`, default **white (`#ffffff`)**, and is canonicalized to lowercase. Source pixels are composited onto that color before JPEG encoding, so transparency never silently becomes black. JPEG encoding is lossy, including at quality 100; converting a JPEG to PNG cannot recover details previously lost to JPEG compression.

PNG output preserves alpha. `quality` and `background` are rejected for PNG rather than silently ignored. Conversion rejects resize-only options. Unknown fields, null values, invalid types, unsupported formats and out-of-range dimensions/quality are rejected deterministically. Defaults are materialized in the immutable manifest and copied into the job payload, so future defaults cannot change already accepted work. Thumbnail's existing `{}` canonical form and payload remain unchanged.

## API and idempotency

Use the existing routes:

```text
POST /v1/processing-batches
PUT  /v1/processing-batches/{batch_id}/items/{item_id}/content
POST /v1/processing-batches/{batch_id}/seal
GET  /v1/processing-batches/{batch_id}
GET  /v1/processing-batches/{batch_id}/items?limit=20&after=...
```

Creation still requires `Idempotency-Key`. One manifest has one immutable operation/options object and 1–25 stable item IDs. New work is **201**, an identical creation replay **200**, and a conflicting canonical manifest **409**. The selected operation becomes the real job type; source dimensions and normalized options are captured from validated server data in its payload.

Item uploads remain bounded raw JPEG/PNG requests. Initial acceptance is **202**, identical content replay **200**, conflicting content **409**. Intake validates operation-specific source dimensions before accepting the item. Accepted item + matching operation/options job + initial outbox event commit together. Source bytes, manifest identity and job identity survive an API restart; repeating an upload does not allocate another processing attempt. The existing open/sealed distinction, pagination and job-derived counts are unchanged.

The original `POST /v1/images`, four-image `POST /v1/batches`, batch response shape and `/v1/jobs/{id}/thumbnail` behavior remain intact. New operations are available only through the additive Processing Studio manifest contract, not arbitrary public job payload submission.

## Winning output contract and downloads

New resize/conversion job results contain:

```json
{
  "output_id": "job-UUID",
  "attempt_id": "winning-attempt-UUID",
  "operation": "image.convert",
  "output_ref": "result.jpg",
  "mime_type": "image/jpeg",
  "format": "jpeg",
  "width": 800,
  "height": 600,
  "bytes": 12345
}
```

The example illustrates field names, not a measured output. UUIDs and byte size are actual server values in real responses. `output_ref` is a fixed validated basename, never a client path: `result.png` or `result.jpg`. Files remain under server UUID job/attempt directories. A succeeded item's output URL is:

```text
GET /v1/jobs/{job_id}/output
```

The route resolves only the current PostgreSQL winning result. It verifies operation/payload bounds, job/attempt UUIDs, expected fitted or preserved dimensions, format, MIME, filename and byte count. It checks the regular file and fully decodes it before serving. Invalid/truncated/tampered output returns **409**, missing output **404**, and unfinished jobs **409**. JPEG responses use `image/jpeg` and an `.jpg` attachment; PNG responses use `image/png` and `.png`. Headers retain `nosniff` and `no-store`.

Generic downloads also accept thumbnails by delegating to the unchanged thumbnail route, including its historical result compatibility and attachment naming. The original thumbnail endpoint continues to reject non-thumbnail jobs.

## Ownership, retries and filesystem safety

There is no replacement worker or delivery protocol. Claiming, heartbeats, automatic recovery, retry generations, publisher confirmations and manual ACKs continue through the established engine. Terminal updates require current `running` state, worker and attempt UUID and a valid lease. The existing thumbnail identity predicate is extended to resize/conversion rather than bypassed.

Migration 9 adds SQL checks for new payload/result metadata and a deferred terminal-ownership trigger for new operations. The trigger checks the database clock and matching attempt history at the pre-commit boundary, rejecting a worker whose lease expired after the initial update. It distinguishes legitimate third-attempt abandonment/exhaustion from a late worker write. Rows remain locked through commit; a recovery process cannot concurrently claim the same job. A rejected ownership commit maps back to `ErrOwnershipLost`.

The processor syncs a bounded staged file, verifies server-generated metadata, and finalizes into an exclusive attempt directory. Finalization never replaces an existing attempt directory. Old/stale attempts may retain candidate files, but cannot publish winning metadata or overwrite another attempt. The generic downloader does not search directories or choose the newest candidate; PostgreSQL selects the winner.

Storage/I/O failures continue through bounded retries. Invalid options, missing/invalid sources and excessive encoded output are permanent failures. An encoded output exceeding its cap is classified as `output_too_large`, with no automatic format fallback or unbounded retry loop. Partial stages from ordinary errors are removed only by the request/attempt that owns them. Existing orphan limitations remain: a process interruption can leave charged files; there is no destructive orphan collector or cross-resource atomic transaction claim.

## Operation-aware storage admission

The total logical budget remains **256 MiB**. Each thumbnail job reserves three 512 KiB candidates; each resize/conversion job reserves three 2 MiB candidates (**6 MiB**). Original inputs, staged candidates, successful outputs, stale/failed candidates and unrecognized files remain part of accounting.

Known generation bytes consume an existing operation-specific allowance and are not added again. Only recorded generations within their operation cap receive credit. Unknown generations, over-cap files and unrelated/orphan files are charged fully. The normal shared admission lock still coordinates every API image endpoint without holding a transaction across an upload.

The admission catalogue now also reads each durable manifest's selected operation by stable input ID. Therefore a resize/conversion input finalized before its item/job transaction commits still retains its six MiB allowance. Truly unassociated inputs are conservatively charged at the larger allowance when using coordinated admission. Existing committed thumbnail inputs retain their smaller allowance. A same-content replay uses existing bytes and does not allocate another reservation; all retries share the same bounded per-job candidate allowance.

Before a new input is staged, the check includes up to 5 MiB of incoming bytes plus the selected operation's full candidate allowance. Twenty-five maximum-size inputs with new-operation allowances would exceed 256 MiB even before retained data; the 25-item maximum is not a promise of admission. Old data and orphans are preserved, and insufficient space returns **507**. Unused allowances remain conservative after completion to cover retained/stale candidates. This is application logical-byte accounting, not an OS-wide disk quota or protection against external/manual storage modification.

## Migrations and development status

- `00009_add_image_resize.sql`: extends job/manifest validation for resize, adds payload/result metadata checks, generalizes matching-intent validation and adds deferred ownership protection. It does not rewrite existing payloads or add an execution table.
- `00010_add_image_conversion.sql`: extends those validated contracts to conversion and adds its stricter source limits. It was introduced only after resize unit and real-pipeline tests passed. Keeping this separate avoids editing a migration already applied to validate resize.

Back up and review migrations 8 through 10 before upgrading an existing installation. Tests exercise the isolated database and broker, not development data. Down migrations refuse to invalidate retained new-operation data.

## Validation and remaining limits

Validation uses the existing isolated PostgreSQL database and RabbitMQ test vhost, fresh temporary storage, one dispatcher and one worker. Go parallelism is bounded to two runtime processors and one build/package at a time; dependencies remain offline/cached. Resize tests passed before conversion was implemented.

Unit tests cover resize geometry and pixels, maximum bounds, optional bounded upscaling, option validation/defaults, all conversion pairs, exact PNG alpha, explicit/default JPEG backgrounds, MIME/reference metadata and output byte bounds. One bounded 1 MP negative fixture verifies a real 2 MiB encoded-output rejection without a candidate or staging leak; it is a correctness test, not a benchmark. Operation limits reject large source headers before decoding.

Real integration tests cover selected job/options/outbox persistence, duplicate safety, PNG/JPEG worker delivery/download, conversion restart/resume, stale attempts, unsafe metadata/references, corrupted output rejection, a lease expiring between update and commit, operation-aware orphan reservation, bounded retries, and third-expired-attempt failure. The existing 2A tests retain legacy four-image and thumbnail coverage. Scoped fixture cleanup removes only its own rows and verifies pre-existing table fingerprints; the older reset-based suites are not run here.

This project does not claim sustained production throughput or resilience to arbitrary external filesystem changes. The current browser workflow is documented in the [demo walkthrough](studio-demo.md).
