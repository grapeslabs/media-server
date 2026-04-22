# API Reference

This document describes the Media Server HTTP API.

## Transport

The service supports two API modes:

- `api_type = "tcp"`: HTTP on `api_listen_addr` (example `0.0.0.0:1111`)
- `api_type = "unix"`: HTTP over Unix socket `api_unix_socket` (socket permissions `0660` at startup)

Examples:

```bash
# TCP
curl -s http://127.0.0.1:1111/api/v1/stream/list

# Unix socket
curl --unix-socket /tmp/videostream.sock -s http://localhost/api/v1/stream/list
```

## Authentication

No built-in auth is currently implemented.
Protect API access with network and proxy controls.

## Conventions

- JSON APIs use `Content-Type: application/json`.
- Unknown JSON fields are rejected (`400`) for stream-management `POST` endpoints (`add`, `update`, `pause`, `resume`).
- Exception: `DELETE /api/v1/stream/del` parses JSON body with permissive `json.Unmarshal`, so unknown fields are ignored there.
- If the configuration manager is not initialized, stream-management and archive-routing entrypoints return `500` (`config manager not initialized`) instead of panicking.
- Time range parameters support:
  - RFC3339 / RFC3339Nano,
  - local time format `YYYY-MM-DDTHH:MM:SS`.

Common JSON envelope for stream-management endpoints:

```json
{
  "status": "ok",
  "data": {}
}
```

Error envelope (stream-management endpoints):

```json
{
  "status": "error",
  "error": "error message"
}
```

Archive/HLS endpoints may return:

```json
{
  "error": "error message"
}
```

## 1. Stream Management

## `GET /api/v1/stream/list`

Returns all configured streams.

Response `200`:

```json
{
  "status": "ok",
  "data": {
    "count": 1,
    "streams": [
      {
        "stream_uid": "camera-1",
        "url": "rtsp://user:pass@10.0.0.10:554/Streaming/Channels/101",
        "output_dir": "/var/www/hls/camera-1",
        "segment_duration": 10,
        "mount_path": "camera/1",
        "transcode_mount_path": "camera/1/transcoded",
        "enable_hls": true,
        "enable_rtsp": true,
        "transcode_video_codec": "h264",
        "transcode_audio_codec": "aac",
        "archive": {
          "depthHours": 24,
          "disabled": false,
          "archive_offload_backend": "",
          "archive_local_retention_hours": 0
        },
        "bitrate_kbps": 1450
      }
    ]
  }
}
```

## `GET /api/v1/stream/get?stream_uid=<uid>`

Returns one stream by UID.

Errors:

- `400` if `stream_uid` missing
- `404` if not found

## `POST /api/v1/stream/add`

Adds a stream and starts it.

Request body:

```json
{
  "url": "rtsp://user:pass@10.0.0.10:554/Streaming/Channels/101",
  "stream_uid": "camera-1",
  "output_dir": "/var/www/hls/camera-1",
  "segment_duration": 10,
  "mount_path": "/camera/1",
  "transcode_mount_path": "/camera/1/transcoded",
  "enable_hls": true,
  "enable_rtsp": true,
  "transcode_video_codec": "h264",
  "transcode_audio_codec": "aac",
  "depthHours": 24,
  "archive_disabled": false,
  "archive_offload_backend": "",
  "archive_local_retention_hours": 0
}
```

Notes:

- if `stream_uid` is omitted, server generates UUID;
- if `enable_hls=true` and `output_dir` omitted, server uses `base_archive_dir/stream_uid`;
- if `archive_disabled=true`, archive/timeshift endpoints are unavailable and only live segments are retained; `depthHours` is ignored;
- empty `archive_offload_backend` keeps local-only archive behavior;
- non-empty `archive_offload_backend` must reference an existing backend name from `storage_backends` or request fails with `400`;
- `archive_local_retention_hours` must be `>= 0` or request fails with `400`;
- at least one of `enable_hls` or `enable_rtsp` must be true;
- stream start is asynchronous; if stream config is changed or removed before async start executes, outdated start is skipped.

Response `200`:

```json
{
  "status": "ok",
  "data": {
    "stream_uid": "camera-1"
  }
}
```

## `POST /api/v1/stream/update`

Replaces existing stream settings (full update model).

- `stream_uid` is required;
- stream must already exist;
- omitted optional fields reset to defaults/empty according to normalization rules;
- restart is asynchronous; only the latest saved config snapshot is allowed to start.

Request body example:

```json
{
  "stream_uid": "camera-1",
  "url": "rtsp://user:pass@10.0.0.10:554/Streaming/Channels/101",
  "output_dir": "/var/www/hls/camera-1",
  "segment_duration": 10,
  "mount_path": "/camera/1",
  "transcode_mount_path": "/camera/1/transcoded",
  "enable_hls": true,
  "enable_rtsp": true,
  "transcode_video_codec": "h264",
  "transcode_audio_codec": "aac",
  "depthHours": 24,
  "archive_disabled": false,
  "archive_offload_backend": "archive-s3",
  "archive_local_retention_hours": 24
}
```

Response `200`:

```json
{
  "status": "ok"
}
```

## `POST /api/v1/stream/pause`

Request:

```json
{
  "stream_uid": "camera-1"
}
```

Response: `200` with `{"status":"ok"}`.

## `POST /api/v1/stream/resume`

Request:

```json
{
  "stream_uid": "camera-1"
}
```

Response: `200` with `{"status":"ok"}`.

## `DELETE /api/v1/stream/del`

UID can be passed as query param:

```bash
curl -X DELETE "http://127.0.0.1:1111/api/v1/stream/del?stream_uid=camera-1"
```

or JSON body:

```json
{
  "stream_uid": "camera-1"
}
```

Response `200`:

```json
{
  "status": "ok",
  "data": {
    "deleted": "camera-1"
  }
}
```

## 2. Camera Scan

## `POST /api/v1/camera-scan/start`

Starts asynchronous camera discovery in provided network range.

Example:

```bash
curl -s -X POST "http://127.0.0.1:1111/api/v1/camera-scan/start" \
  -H "Content-Type: application/json" \
  -d '{
    "networkRange": "192.168.1.0/24"
  }'
```

Request body:

```json
{
  "networkRange": "192.168.1.0/24"
}
```

Response `200`:

```json
{
  "status": "ok",
  "data": {
    "scanId": "scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d",
    "status": "running",
    "progress": 0
  }
}
```

Errors:

- `400` invalid range or disabled feature
- `429` max concurrent scans reached

## `GET /api/v1/camera-scan/status?scan_id=<scanId>`

Returns status/progress and summary counters.

`status` values: `running`, `completed`, `failed`, `canceled`.

Example:

```bash
curl -s "http://127.0.0.1:1111/api/v1/camera-scan/status?scan_id=scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d"
```

Response `200`:

```json
{
  "status": "ok",
  "data": {
    "scanId": "scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d",
    "status": "running",
    "progress": 42,
    "startedAt": "2026-03-20T10:00:00Z",
    "finishedAt": null,
    "summary": {
      "hostsTotal": 256,
      "hostsProcessed": 108,
      "hostsReachable": 31,
      "camerasFound": 7,
      "screenshotsDone": 2,
      "errorsCount": 1
    },
    "error": ""
  }
}
```

## `GET /api/v1/camera-scan/results?scan_id=<scanId>`

Returns partial/final discovered cameras list.

Example:

```bash
curl -s "http://127.0.0.1:1111/api/v1/camera-scan/results?scan_id=scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d"
```

Response `200` (fragment):

```json
{
  "status": "ok",
  "data": {
    "scanId": "scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d",
    "status": "completed",
    "progress": 100,
    "summary": {
      "hostsTotal": 256,
      "hostsProcessed": 256,
      "hostsReachable": 54,
      "camerasFound": 11,
      "screenshotsDone": 5,
      "errorsCount": 0
    },
    "cameras": [
      {
        "cameraId": "e5a3c3e8749f3e58",
        "ipAddress": "192.168.1.15",
        "port": 554,
        "macAddress": "44:a4:2d:11:22:33",
        "model": "ds-2cd2043g2",
        "vendor": "hikvision",
        "streamUrl": "rtsp://192.168.1.15:554/stream1",
        "isPasswordProtected": false,
        "hasScreenshot": true,
        "screenshotUrl": "/api/v1/camera-scan/screenshot?scan_id=scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d&camera_id=e5a3c3e8749f3e58",
        "detectedProtocols": ["ONVIF", "RTSP", "HTTP"]
      }
    ],
    "warnings": []
  }
}
```

Fields in `cameras[]`:

- `cameraId`
- `ipAddress`
- `port`
- `macAddress`
- `model`
- `vendor`
- `streamUrl`
- `isPasswordProtected`
- `hasScreenshot`
- `screenshotUrl`
- `detectedProtocols`

## `POST /api/v1/camera-scan/cancel`

Example:

```bash
curl -s -X POST "http://127.0.0.1:1111/api/v1/camera-scan/cancel" \
  -H "Content-Type: application/json" \
  -d '{
    "scan_id": "scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d"
  }'
```

Request body:

```json
{
  "scan_id": "scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d"
}
```

Response: `200` with `{"status":"ok"}`.

## `GET /api/v1/camera-scan/screenshot?scan_id=<scanId>&camera_id=<cameraId>`

Returns JPEG screenshot captured during scan (`image/jpeg`) or `404` if not found.

Example:

```bash
curl -o camera.jpg \
  "http://127.0.0.1:1111/api/v1/camera-scan/screenshot?scan_id=scan_2f8ef930-8f7d-4d89-a580-4e17ea0cf07d&camera_id=e5a3c3e8749f3e58"
```

## 3. HLS Live and Archive

Routes in this section are **GET-only** (`POST`/`DELETE` return `405 Method Not Allowed`).

## `GET /api/v1/stream/{stream_uid}/live/index.m3u8`

Returns live HLS playlist (`application/vnd.apple.mpegurl`).

## `GET /api/v1/stream/{stream_uid}/live/{segment_path}`

Returns live `.ts` segment.

## `GET /api/v1/stream/{stream_uid}/archive/index.m3u8`

Returns archive manifest for time range.

If `archive_disabled=true` for the stream, this endpoint returns `400` with `{ "error": "archive disabled" }`.

Query params:

- `startTime` or `start_time`
- `endTime` or `end_time`

Time formats:

- `2026-03-04T10:00:00Z`
- `2026-03-04T13:00:00+03:00`
- `2026-03-04T13:00:00` (server local time)

## `GET /api/v1/stream/{stream_uid}/archive/{segment_path}`

Returns archived `.ts` segment.

## 4. Archive Download API

## `POST /api/v1/stream/{stream_uid}/archive/download`

Creates MP4 archive generation task for time range.

Query params:

- `startTime` or `start_time`
- `endTime` or `end_time`

Example:

```bash
curl -s -X POST \
  "http://127.0.0.1:1111/api/v1/stream/camera-1/archive/download?startTime=2026-03-04T09:00:00Z&endTime=2026-03-04T09:10:00Z"
```

Response `202`:

```json
{
  "requestId": "camera-1_1772618400",
  "message": "Archive creation started.",
  "expiresAt": "2026-03-04T10:10:00Z"
}
```

## `GET /api/v1/stream/{stream_uid}/archive/status/{request_id}`

`request_id` is scoped to the same `{stream_uid}`. If it belongs to another stream, response is `404 NotFound`.

Response `200`:

```json
{
  "requestId": "camera-1_1772618400",
  "status": "Completed",
  "expiresAt": "2026-03-04T10:10:00Z",
  "error": null
}
```

If task not found: `404` with `{"requestId":"...","status":"NotFound"}`.

## `GET /api/v1/stream/{stream_uid}/archive/download/{request_id}`

Downloads generated MP4 if task status is `Completed`.

`request_id` must belong to `{stream_uid}`; otherwise response is `404`.

## `DELETE /api/v1/stream/{stream_uid}/archive/download/{request_id}`

Deletes task status and output file.

`request_id` must belong to `{stream_uid}`; otherwise response is `404`.

Expected success: HTTP `204 No Content`.

## 5. RTSP Archive Playback URL

## `GET /api/v1/stream/rtsp/{stream_uid}/rtsp-{start_ts}-{duration_sec}`

Returns RTSP URL for archive playback.
Playback uses available archive segments for the requested window regardless of storage tier (local or configured offload backend).

Example:

```bash
curl -s \
  "http://127.0.0.1:1111/api/v1/stream/rtsp/camera-1/rtsp-1772618400-60"
```

Response:

```json
{
  "status": "ok",
  "data": {
    "url": "rtsp://127.0.0.1:8554/archive/camera-1/1772618400/60"
  }
}
```

## 6. Timeshift and Direct Media Routes

These routes are fully supported and are served from root path (`/`).
All routes in this section are **GET-only** (`POST`/`DELETE` return `405 Method Not Allowed`).

## `GET /{stream_uid}/index.m3u8`
## `GET /{stream_uid}/video.m3u8`
## `GET /{stream_uid}/mono.m3u8`

Returns current live playlist for the stream.

Example:

```bash
curl -s "http://127.0.0.1:1111/camera-1/index.m3u8"
```

## `GET /{stream_uid}/timeshift_rel-{offset_seconds}.m3u8`
## `GET /{stream_uid}/index-timeshift_rel-{offset_seconds}.m3u8`
## `GET /{stream_uid}/video-timeshift_rel-{offset_seconds}.m3u8`

Builds playlist relative to current server time.
Server accepts `*-timeshift_rel-{offset_seconds}.m3u8` format; `index-...` and `video-...` are commonly used variants.
If `archive_disabled=true` for the stream, timeshift endpoints return `400` with `archive disabled`.

Example:

```bash
curl -s "http://127.0.0.1:1111/camera-1/timeshift_rel-120.m3u8"
```

## `GET /{stream_uid}/{kind}-{start_ts}-{duration}.m3u8`

Builds playlist for fixed absolute time range.

- `kind`: `index`, `video`, or `mono`
- `start_ts`: Unix timestamp (seconds)
- `duration`: duration in seconds

Example:

```bash
curl -s "http://127.0.0.1:1111/camera-1/index-1772618400-60.m3u8"
```

## `GET /{stream_uid}/{unix_ts}.jpg`
## `GET /{stream_uid}/{YYYY}/{MM}/{DD}/{HH}/{mm}/{ss}.jpg`

Returns JPEG screenshot extracted from nearest TS segment.

Examples:

```bash
curl -o shot.jpg "http://127.0.0.1:1111/camera-1/1772618400.jpg"
curl -o shot2.jpg "http://127.0.0.1:1111/camera-1/2026/03/04/10/20/00.jpg"
```

## `GET /{stream_uid}/{archive_relative_path}.ts`

Direct TS segment download from stream archive/output directory.

Example:

```bash
curl -O "http://127.0.0.1:1111/camera-1/2026/03/04/10/segment_2026-03-04_10-20-00.ts"
```

## Error behavior for root-path routes

- `404` when stream/segment not found or path does not match supported format.
- `400` for malformed timeshift/screenshot parameters.
- `500` for runtime screenshot generation errors (FFmpeg extraction failure).

## Notes on `#EXT-X-GAP`

Timeshift and filtered manifests (`timeshift_rel-*`, `{kind}-{ts}-{dur}.m3u8`) may contain
`#EXT-X-GAP` tags for archive gaps. This is controlled by the global server option
`hls_gap_tags` in `config.toml` (default: `true`).

Set `hls_gap_tags = false` to suppress GAP placeholders - the manifest will contain only
real segments with no gap entries. See [configuration reference](configuration.md#top-level-fields).
