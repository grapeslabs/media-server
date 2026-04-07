# Configuration Reference

Media Server reads configuration from `config.toml` in the current working directory.

Configuration example: [`streamer/config.example.toml`](../streamer/config.example.toml).

## Startup Behavior

- Missing `config.toml`: service creates it with defaults.
- Empty `config.toml`: service writes defaults and continues.
- Invalid TOML syntax: startup fails.
- Invalid top-level config: startup fails.
- Invalid `[[streams]]` block: only that stream is skipped; other valid streams still start.
- Unknown keys: ignored with warning log.

## Top-Level Fields

| Field | Type | Default | Required | Notes |
|---|---|---:|---|---|
| `rtsp_address` | string | `":8554"` | yes | RTSP listen address for internal RTSP server. |
| `rtsp_write_queue_size` | integer | `16384` | no | RTSP per-client outbound queue size (packets), must be power of two. Memory impact is approximately `queue_size × avg_packet_size × clients`. |
| `api_type` | string | `"unix"` | yes | `unix` or `tcp`. |
| `api_unix_socket` | string | `"/tmp/videostream.sock"` | when `api_type=unix` | HTTP over UNIX socket. |
| `api_listen_addr` | string | `":8555"` | when `api_type=tcp` | HTTP over TCP, e.g. `0.0.0.0:1111`. |
| `log_level` | string | `"info"` | no | `debug`, `info`, `warn`, `error`, `critical`. |
| `base_archive_dir` | string | `"/var/www"` | yes | Base dir for auto-generated stream output dirs. |
| `archive_dir` | string | `"/var/www/archive"` | no | MP4 archive output directory. |
| `status_file_dir` | string | `"/var/www/status"` | no | Archive task state files (`*.json`). |
| `archive_lifetime` | integer | `30` | yes | Minutes before archive task expiration; must be `> 0`. |
| `hls_gap_tags` | bool | `true` | no | Insert `#EXT-X-GAP` tags in timeshift/filtered manifests. Set `false` to emit only real segments, omitting gap placeholders. |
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
| `input_url` | string | yes | - | Must be valid `rtsp://...`, `rtsps://...`, or `http(s)://...` URL. |
| `enable_hls` | bool | yes | `false` | At least one of `enable_hls`/`enable_rtsp` must be true. |
| `enable_rtsp` | bool | yes | `false` | If true, at least one RTSP mount is required. |
| `output_dir` | string | no | auto for HLS | Auto: `base_archive_dir/stream_uid` when HLS enabled and value omitted. |
| `segment_duration` | integer | no | `10` | Allowed range: `4..59`. |
| `mount_path` | string | conditional | empty | RTSP source mount path, normalized without leading slash internally. |
| `transcode_mount_path` | string | conditional | empty | RTSP transcoded mount path. |
| `transcode_video_codec` | string | no | `""` | `""`, `h264`, `h265` (aliases: `avc`, `hevc`). |
| `transcode_audio_codec` | string | no | `""` | `""`, `copy`, `aac`, `opus`, `pcma`, `pcm_alaw`, `pcmu`, `pcm_mulaw`. |
| `archive_depth_hours` | integer | no | `0` | Per-stream archive cleanup depth; `<=0` disables cleanup loop. |
| `archive_disabled` | bool | no | `false` | If `true`, archive is not written and only live segments are kept; `archive_depth_hours` is ignored. |

## Validation Rules

- `output_dir` must be an absolute Unix path.
- `output_dir` cannot point to restricted system directories (`/etc`, `/usr`, `/var/lib`, etc.).
- Mount paths must be Unix-style, no `..`, only safe segment characters.
- Mount paths must be globally unique across all streams.
- If `mount_path == transcode_mount_path`, transcode mount is dropped.

## HLS Codec Support

- HLS remux supports video: `h264`, `hevc`, `mpeg2video`; audio: `aac`, `mp2`, `mp3`, `ac3`, `eac3`.
- VP8/VP9 sources are transcoded to H.264 for HLS when `transcode_video_codec` is empty.

## Runtime Persistence

API operations (`add`, `update`, `del`) modify in-memory config and then save to disk.
Ensure `config.toml` is writable for the running process/container.

If config file is read-only, API calls can partially work at runtime but changes will not persist across restart.

## Sentry and APM Notes

- `sentry_dsn` must be a full DSN URL (`https://<key>@<host>/<project_id>`).
- Invalid DSN does not terminate startup; Sentry is disabled and error is logged.
- If tracing is enabled without explicit sample rate, service uses `1.0`.
- HTTP API requests are wrapped by Sentry HTTP middleware for transaction capture.

## Example Production Config

```toml
rtsp_address = ":8554"
rtsp_write_queue_size = 16384 # packets per RTSP client; power of two required
api_type = "tcp"
api_listen_addr = "0.0.0.0:1111"
log_level = "info"

base_archive_dir = "/var/www"
archive_dir = "/var/www/archive"
status_file_dir = "/var/www/status"
archive_lifetime = 30
hls_gap_tags = true  # optional; default true - set false to disable EXT-X-GAP tags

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

[[streams]]
stream_uid = "camera-1"
input_url = "rtsp://user:password@10.0.0.10:554/Streaming/Channels/101"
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
```
