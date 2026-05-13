# Configuration Reference

Media Server reads configuration from `config.toml` in the current working directory.

Configuration example: [`streamer/config.example.toml`](../streamer/config.example.toml).

## Startup Behavior

- Missing `config.toml`: service creates it with defaults.
- Empty `config.toml`: service writes defaults and continues.
- Invalid TOML syntax: startup fails.
- Invalid top-level config: startup fails.
- Invalid `[[storage_backends]]` entry: startup fails.
- Invalid backend type-specific keys or offload backend references: config load fails startup.
- Invalid `[[streams]]` block with stream-local errors is skipped; other valid streams still start. Cross-stream and post-normalization checks are still fatal, including duplicate HLS `output_dir` values, invalid `archive_offload_backend` references, and negative `archive_local_retention_hours`.
- Unknown top-level keys: ignored with warning log.
- Unknown or unsupported keys inside `[[storage_backends]]`: startup fails.

## Top-Level Fields

| Field | Type | Default | Required | Notes |
|---|---|---:|---|---|
| `rtsp_address` | string | `":8554"` | yes | RTSP listen address for internal RTSP server. |
| `rtsp_write_queue_size` | integer | `16384` | no | RTSP per-client outbound queue size (packets), must be power of two. Memory impact is approximately `queue_size x avg_packet_size x clients`. |
| `rtsp_read_timeout_ms` | integer | `15000` | no | RTSP socket read timeout used by FFmpeg input. Increase for unstable links where streams drop with `ReadFrame failed ... End of file`. |
| `api_type` | string | `"unix"` | yes | `unix` or `tcp`. |
| `api_unix_socket` | string | `"/tmp/videostream.sock"` | when `api_type=unix` | HTTP over UNIX socket. Socket file permissions are set to `0660` at startup. |
| `api_listen_addr` | string | `":8555"` | when `api_type=tcp` | HTTP over TCP, e.g. `0.0.0.0:1111`. |
| `log_level` | string | `"info"` | no | `debug`, `info`, `warn`, `error`, `critical`. |
| `base_archive_dir` | string | `"/var/www"` | yes | Base dir for auto-generated stream output dirs. |
| `archive_dir` | string | `"/var/www/archive"` | no | MP4 archive output directory. |
| `status_file_dir` | string | `"/var/www/status"` | no | Archive task state files (`*.json`). |
| `archive_lifetime` | integer | `30` | yes | Minutes before archive task expiration; must be `> 0`. |
| `hls_gap_tags` | bool | `true` | no | Insert `#EXT-X-GAP` tags in timeshift/filtered manifests. Set `false` to emit only real segments, omitting gap placeholders. |
| `hls_durability_sync_mode` | string | `"always"` | no | HLS durability flush strategy: `always` (sync each closed segment) or `batch` (grouped background durability flush). |
| `storage_backends` | array[table] | `[]` | no | Flat backend registry for archive offload (`s3`, `sftp`, `ftp`). |
| `offload_workers` | integer | `4` | no | Global offload worker pool size (`> 0`). |
| `offload_sweep_interval_min` | integer | `5` | no | Global periodic sweep interval in minutes (`> 0`). |
| `offload_lease_timeout_min` | integer | `10` | no | Lease timeout for stale `in_progress` recovery in minutes (`> 0`). |
| `camera_scan_enabled` | bool | `true` | no | Enable camera discovery API module. |
| `camera_scan_max_hosts` | integer | `256` | no | Maximum hosts allowed in one scan request (default: one /24 subnet). |
| `camera_scan_max_concurrent` | integer | `1` | no | Maximum simultaneous active scans. |
| `camera_scan_host_workers` | integer | `64` | no | Worker pool size for host probing. |
| `camera_scan_port_timeout_ms` | integer | `600` | no | TCP connect timeout per scanned port. |
| `camera_scan_probe_timeout_ms` | integer | `2500` | no | Timeout for RTSP/HTTP/ONVIF probing steps. |
| `camera_scan_result_ttl_minutes` | integer | `1440` | no | Keep completed scan results for this long before cleanup. |
| `camera_scan_screenshot_dir` | string | `"/var/www/status/camera_scan/screenshots"` | no | Temporary storage for camera screenshots. |
| `camera_scan_private_only` | bool | `false` | no | If `true`, reject scan ranges outside private/link-local/loopback networks. |
| `camera_scan_common_ports` | array[int] | `[80,443,554,8000,8080,34567,37777,8554]` | no | Base ports used by port scan phase. |
| `camera_scan_common_port_ranges` | array[string] | `[]` | no | Optional inclusive ranges, e.g. `["1000-11000"]`. |
| `sentry_dsn` | string | `""` | no | Empty means Sentry disabled. |
| `sentry_environment` | string | `""` | no | Example: `production`, `staging`. |
| `sentry_release` | string | `""` | no | Example: `media-server@1.0.0`. |
| `sentry_server_name` | string | `""` | no | Overrides hostname sent to Sentry. |
| `sentry_min_level` | string | `"error"` | no | Minimum log level sent to Sentry. |
| `sentry_enable_tracing` | bool | `false` | no | Enables Sentry APM transactions. |
| `sentry_traces_sample_rate` | float | `0` | no | Range `[0..1]`. |
| `sentry_profiles_sample_rate` | float | `0` | no | Range `[0..1]`; enabled only if SDK supports profiling. |

## Stream Fields (`[[streams]]`)

| Field | Type | Required | Default | Notes |
|---|---|---|---:|---|
| `stream_uid` | string | yes | - | UUID or slug `[A-Za-z0-9._-]{1,64}`; `.` and `..` are forbidden. |
| `input_url` | string | yes | - | Must be valid `rtsp://...`, `rtsps://...`, or `http(s)://...` URL. Embedded credentials must be percent-encoded when they contain reserved URL characters. |
| `enable_hls` | bool | yes | `false` | At least one of `enable_hls`/`enable_rtsp` must be true. |
| `enable_rtsp` | bool | yes | `false` | If true, at least one RTSP mount is required. |
| `output_dir` | string | no | auto for HLS | Auto: `base_archive_dir/stream_uid` when HLS enabled and value omitted. Must be unique across HLS-enabled streams. |
| `segment_duration` | integer | no | `10` | Allowed range: `4..59`. |
| `mount_path` | string | conditional | empty | RTSP source mount path, normalized without leading slash internally. |
| `transcode_mount_path` | string | conditional | empty | RTSP transcoded mount path. |
| `transcode_video_codec` | string | no | `""` | `""`, `h264`, `h265` (aliases: `avc`, `hevc`). |
| `transcode_audio_codec` | string | no | `""` | `""`, `copy`, `aac`, `opus`, `pcma`, `pcm_alaw`, `pcmu`, `pcm_mulaw`. |
| `archive_depth_hours` | integer | no | `0` | Per-stream archive cleanup depth; `<=0` disables cleanup loop. |
| `archive_disabled` | bool | no | `false` | If `true`, archive is not written and only live segments are kept; `archive_depth_hours` is ignored. |
| `archive_offload_backend` | string | no | `""` | Backend name from `[[storage_backends]]`. Empty keeps local-only behavior. |
| `archive_local_retention_hours` | integer | no | `0` | Local-retention policy for offloaded payloads. Must be `>= 0`. `0` allows immediate post-verify local cleanup; `>0` keeps local payload until retention window expires. |

Credential encoding note:

- If the username or password embedded in `input_url` contains reserved URL characters such as `%`, `@`, `/`, `?`, or `#`, percent-encode them before saving the URL.
- Example raw password `Cam%Vault@42` becomes `Cam%25Vault%4042` in URL form: `rtsp://user:Cam%25Vault%4042@10.0.0.10:554/Streaming/Channels/101`.

## Storage Backend Fields (`[[storage_backends]]`)

Each backend entry must use the flat schema. Backend names must be unique.
Backend registry is configured in `config.toml`.

### Common rules

- `name` and `type` are required for every backend.
- Backend name `_local` is reserved and cannot be configured.
- Supported `type` values: `s3`, `sftp`, `ftp`.
- `max_concurrent_uploads` is optional and must be `> 0` when provided.
- For `sftp` and `ftp`, `max_concurrent_uploads` also enables reusable transport sessions with the same cap.
- Keys from other backend types are rejected (cross-type leakage is not allowed).

### Offload dispatcher runtime controls

- Offload processing is process-wide and uses event-triggered scheduling plus periodic sweep recovery.
- Streams are configured per `[[streams]]` through `archive_offload_backend`.
- Worker pool size comes from top-level `offload_workers` (default `4`).
- Sweep interval comes from top-level `offload_sweep_interval_min` (default `5`).
- Lease timeout comes from top-level `offload_lease_timeout_min` (default `10`).
- After upload success, remote object verification is required before archive metadata is advanced.
- Metadata update is transactional: remote storage metadata, segment storage state (`hybrid`), and job completion state are updated together.
- Local-retention transition is payload-first:
  - local `.ts` payload delete happens first when retention is due and remote verification is present;
  - metadata transition to `storage_state = "remote"` happens only after local delete success (or file already absent).
- Local payload delete failure keeps metadata in hybrid state; no premature DB cleanup is applied.

### Type `s3`

Required keys:

- `name`, `type`, `endpoint`, `bucket`, `access_key_id`, `secret_access_key`

Optional keys:

- `region`, `prefix`, `use_ssl`, `max_concurrent_uploads`

### Type `sftp`

Required keys:

- `name`, `type`, `host`, `username`, `base_path`, and exactly one of `password` or `key_path`

Optional keys:

- `port`, `known_hosts_path`, `host_key_sha256`, `max_concurrent_uploads`

Runtime behavior:

- Supports writable backend contract: `Open`, `Put`, `Stat`, `Delete`.
- Host key verification can use `known_hosts_path` or pinned `host_key_sha256`.
- `known_hosts_path` and `host_key_sha256` cannot be set together.
- `host_key_sha256` must use `SHA256:<base64>` format.
- `Put` uses partial-transfer-safe semantics: upload to a same-directory temporary object (`<final>.part.<nonce>`) and finalize with atomic rename.
- Missing remote object in `Open`/`Stat`/`Delete` maps to deterministic not-found behavior.
- Ambiguous transient upload failures run post-failure `Stat`; if final object size matches expected bytes, upload is treated as successful to keep retries idempotent.

### Type `ftp`

Required keys:

- `name`, `type`, `host`, `username`, `password`, `base_path`

Optional keys:

- `port`, `use_tls`, `max_concurrent_uploads`

Runtime behavior:

- Supports writable backend contract: `Open`, `Put`, `Stat`, `Delete`.
- `use_tls=true` uses explicit TLS FTP session mode.
- `use_tls=false` uses plain FTP transport; use only on trusted internal links.
- `Put` uses partial-transfer-safe semantics: upload to a same-directory temporary object (`<final>.part.<nonce>`) and finalize with rename.
- Missing remote object in `Open`/`Stat`/`Delete` maps to deterministic not-found behavior.
- Ambiguous transient upload failures run post-failure `Stat`; if final object size matches expected bytes, upload is treated as successful to keep retries idempotent.
- Read path remains local-first and targets hinted FTP objects when local payload is absent.

## Validation Rules

- `output_dir` must be an absolute Unix path.
- `output_dir` cannot point to restricted system directories (`/etc`, `/usr`, `/var/lib`, etc.).
- HLS-enabled streams must not share the same `output_dir`.
- Mount paths must be Unix-style, no `..`, only safe segment characters.
- Mount paths must be globally unique across all streams.
- If `mount_path == transcode_mount_path`, transcode mount is dropped.
- `archive_local_retention_hours` must be `>= 0`.
- Non-empty `archive_offload_backend` must reference an existing backend name from `storage_backends`.

## HLS Codec Support

- HLS remux supports video: `h264`, `hevc`, `mpeg2video`; audio: `aac`, `mp2`, `mp3`, `ac3`, `eac3`.
- VP8/VP9 sources are transcoded to H.264 for HLS when `transcode_video_codec` is empty.

## Runtime Persistence

Config-changing API operations (`add`, `update`, `del`) require writable `config.toml`.

If `SaveToDisk` fails (for example, read-only file), the API returns `500` (`failed to persist config`) and rolls back the attempted change so the previous saved configuration remains active.

## Sentry and APM Notes

- `sentry_dsn` must be a full DSN URL (`https://<key>@<host>/<project_id>`).
- Invalid DSN does not terminate startup; Sentry is disabled and error is logged.
- If tracing is enabled without explicit sample rate, service uses `1.0`.
- HTTP API requests are wrapped by Sentry HTTP middleware for transaction capture.

## Example Production Config

```toml
rtsp_address = ":8554"
rtsp_write_queue_size = 16384 # packets per RTSP client; power of two required
rtsp_read_timeout_ms = 15000 # RTSP socket read timeout in milliseconds
api_type = "tcp"
api_listen_addr = "0.0.0.0:1111"
log_level = "info"

base_archive_dir = "/var/www"
archive_dir = "/var/www/archive"
status_file_dir = "/var/www/status"
archive_lifetime = 30
hls_gap_tags = true  # optional; default true - set false to disable EXT-X-GAP tags
hls_durability_sync_mode = "always" # always | batch

sentry_dsn = ""
sentry_environment = "production"
sentry_release = "media-server@1.0.0"
sentry_server_name = ""
sentry_min_level = "error"
sentry_enable_tracing = false
sentry_traces_sample_rate = 0.0
sentry_profiles_sample_rate = 0.0

# Camera scan
camera_scan_enabled = true
camera_scan_max_hosts = 256
camera_scan_max_concurrent = 1
camera_scan_host_workers = 64
camera_scan_port_timeout_ms = 600
camera_scan_probe_timeout_ms = 2500
camera_scan_result_ttl_minutes = 1440
camera_scan_screenshot_dir = "/var/www/status/camera_scan/screenshots"
camera_scan_private_only = false
camera_scan_common_ports = [80,443,554,8000,8080,34567,37777,8554]
camera_scan_common_port_ranges = ["1000-11000"] # optional

[[storage_backends]]
name = "archive-s3"
type = "s3"
endpoint = "s3.example.com"
bucket = "media-archive"
access_key_id = "replace-me"
secret_access_key = "replace-me"
region = "us-east-1"
prefix = "segments/"
use_ssl = true
max_concurrent_uploads = 4

[[storage_backends]]
name = "archive-sftp"
type = "sftp"
host = "sftp.example.com"
username = "media-uploader"
key_path = "/etc/media-server/keys/archive_sftp_ed25519"
# known_hosts_path = "/etc/ssh/ssh_known_hosts"
# host_key_sha256 = "SHA256:REPLACE_WITH_SERVER_HOST_KEY_FINGERPRINT"
port = 22
base_path = "/srv/media/archive"
max_concurrent_uploads = 2

[[storage_backends]]
name = "archive-ftp"
type = "ftp"
host = "ftp.example.com"
username = "media-archive"
password = "replace-me"
port = 21
base_path = "/incoming/archive"
use_tls = true # set false only for trusted plaintext-only FTP endpoints
max_concurrent_uploads = 2

[[streams]]
stream_uid = "camera-1"
input_url = "rtsp://user:Cam%25Vault%4042@10.0.0.10:554/Streaming/Channels/101"
enable_hls = true
enable_rtsp = true
output_dir = "/var/www/hls/camera-1"
segment_duration = 10
mount_path = "/camera/1"
transcode_mount_path = "/camera/1/transcoded"
transcode_video_codec = "h264"
transcode_audio_codec = "aac"
archive_depth_hours = 24
archive_disabled = false
archive_offload_backend = ""
archive_local_retention_hours = 0

[[streams]]
stream_uid = "camera-2"
input_url = "rtsp://user:Cam%25Vault%4042@10.0.0.11:554/Streaming/Channels/101"
enable_hls = true
enable_rtsp = true
output_dir = "/var/www/hls/camera-2"
segment_duration = 10
mount_path = "/camera/2"
transcode_mount_path = "/camera/2/transcoded"
transcode_video_codec = "h264"
transcode_audio_codec = "aac"
archive_depth_hours = 72
archive_disabled = false
archive_offload_backend = "archive-s3"
# archive_offload_backend = "archive-sftp"
# archive_offload_backend = "archive-ftp"
archive_local_retention_hours = 48
```
