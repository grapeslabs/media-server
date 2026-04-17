# Archive Storage and Offload

This guide explains how archive data is stored, read, offloaded, and cleaned up in production.

The archive is index-driven: the database in each stream output directory (`archive.db`) is the source of truth for segment availability and storage locations.

## What The System Stores

- Segment metadata: time range, duration, discontinuity flag, relative path.
- Storage copies: where each segment exists (`_local`, `s3`, `sftp`, `ftp`).
- Offload queue: upload progress, retries, lease ownership, last errors.
- Archive markers: explicit diagnostic intervals (`loss`, `orphan_remote`, `gap`, `discontinuity`).

## Write Path (Segment Publish)

When a segment is finalized:

1. A local file is written.
2. Segment metadata is inserted into `archive.db`.
3. A `_local` storage object row is inserted.
4. If `archive_offload_backend` is configured for the stream, an offload job is queued in the same transaction.

Publish does not block on network upload. Offload runs asynchronously.

## Read Path (Manifest, MP4, Screenshot, Segment Download)

Archive reads are index-based:

1. Query segments in the requested time window from `archive.db`.
2. Prefer local payload.
3. If local payload is missing, use indexed backend hints and open remote payload from the recorded backend/object key.

The read path does not rely on directory walking to discover archive segments.

## Offload Lifecycle

Segment storage states:

- `local`
- `hybrid` (local + remote)
- `remote` (local removed after verified offload and retention policy)

Offload job states:

- `pending`
- `in_progress`
- `retry_wait`
- `degraded`
- `completed`

Retry policy:

- exponential backoff: `1m -> 2m -> 4m -> 8m -> 16m`
- max delay cap: `30m`
- after repeated failures, jobs move to `degraded` and continue to retry on schedule

## Retention and Cleanup

Two policies control cleanup:

- `archive_local_retention_hours`: local copy retention after verified remote offload.
- `archive_depth_hours`: total archive depth for segment expiration.

Cleanup order is payload-first:

1. Delete remote payloads for expired segments.
2. Delete local payload (if present).
3. Finalize metadata rows last.

If remote deletion keeps failing, the system records an `orphan_remote` marker and finalizes metadata so cleanup cannot stall forever.

## Reliability Guarantees

- Restart-safe offload leases prevent duplicate active processing of the same job.
- Stale `in_progress` jobs are reclaimed automatically after lease timeout.
- Upload completion is verified before metadata transitions to remote-available.
- SFTP/FTP uploads use temp object + rename to avoid exposing partial files.
- Local copy is never removed before remote verification passes.

## Compatibility Guarantees

Client-facing behavior remains unchanged:

- Archive/timeshift API endpoints are unchanged.
- Manifest segment URIs remain relative.
- Segment download and screenshot request formats are unchanged.
- MP4 task status/download flow remains unchanged.

Without configured `storage_backends` and `archive_offload_backend`, behavior stays local-only.

## Operating Checklist

- Define backends in `storage_backends`.
- Assign per-stream `archive_offload_backend` only where remote offload is needed.
- Set `offload_workers`, `offload_sweep_interval_min`, `offload_lease_timeout_min` to match load.
- Set `archive_local_retention_hours` and `archive_depth_hours` based on retention goals.
- Monitor offload summary logs for backlog and error growth.
