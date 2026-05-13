# Operations

This guide covers runtime operations, observability, and troubleshooting.

## Logging

Application logs use severity prefixes:

- `[DEBUG]`
- `[INFO]`
- `[WARN]`
- `[ERROR]`
- `[CRITICAL]`

Control verbosity with `log_level` in `config.toml`.
Input URL credentials are redacted in runtime logs (for example, `rtsp://user:pass@...` is logged as masked userinfo).

For native service:

```bash
sudo journalctl -u media_server.service -f
```

If file logging mode is enabled in `systemd`:

```bash
sudo tail -F /var/log/media-server/media_server.log
```

For Docker:

```bash
docker logs -f media-server
```

## Logrotate For File Logging Mode

If you switched unit output to:

```ini
StandardOutput=append:/var/log/media-server/media_server.log
StandardError=append:/var/log/media-server/media_server.log
Environment=MEDIA_LOG_STDOUT_PATH=/var/log/media-server/media_server.log
Environment=MEDIA_LOG_STDERR_PATH=/var/log/media-server/media_server.log
```

use UNIX-safe reopen rotation with `SIGHUP`:

Create `/etc/logrotate.d/media-server`:

```conf
/var/log/media-server/media_server.log {
    daily
    rotate 14
    compress
    delaycompress
    missingok
    notifempty
    create 0640 media-server media-server
    sharedscripts
    postrotate
        /bin/systemctl kill -s HUP --kill-who=main media_server.service >/dev/null 2>&1 || true
    endscript
}
```

`postrotate` sends `SIGHUP` to the main PID only, and the application reopens descriptors and switches to the new active file.

Dry run:

```bash
sudo logrotate -d /etc/logrotate.d/media-server
```

Force rotate test:

```bash
sudo logrotate -f /etc/logrotate.d/media-server
```

## Sentry Observability

The service can forward log events to Sentry and optionally enable APM.

Required for event delivery:

- `sentry_dsn`

Recommended metadata:

- `sentry_environment`
- `sentry_release`
- `sentry_server_name`
- `sentry_min_level`

APM fields:

- `sentry_enable_tracing`
- `sentry_traces_sample_rate`
- `sentry_profiles_sample_rate`

Notes:

- invalid DSN disables Sentry but does not stop service;
- critical logs are flushed immediately;
- HTTP API requests are instrumented through Sentry HTTP middleware.

## Runtime Health Checks

Basic API checks:

```bash
curl -s http://127.0.0.1:1111/api/v1/stream/list
```

RTSP archive URL generation check:

```bash
curl -s http://127.0.0.1:1111/api/v1/stream/rtsp/<stream_uid>/rtsp-<unix_ts>-60
```

HLS live check:

```bash
curl -i http://127.0.0.1:1111/api/v1/stream/<stream_uid>/live/index.m3u8
```

## Data Persistence

Persisted components:

- `config.toml` (stream registry and settings),
- `/var/www/hls/...` (HLS output),
- `/var/www/archive/...` (generated MP4 archive files),
- `/var/www/status/*.json` (archive task statuses).
- `/var/www/status/camera_scan/*.json` (camera scan statuses/results),
- `/var/www/status/camera_scan/screenshots/...` (camera scan screenshots).

Backups should include `/opt/media-server/config.toml` and `/var/www`.

## Troubleshooting

## `missing go.sum entry` during Docker build

Cause: the source tree does not contain a complete committed `go.mod` and `go.sum` pair for the build you are running.

Fix:

- update and save `go.mod` and `go.sum` in the source tree first;
- rerun the image build after the module files are complete.

## `go-astiav ... could not determine what C.... refers to`

Cause: FFmpeg version mismatch or incomplete headers.

Fix:

- use FFmpeg `8.0.x`,
- ensure shared libs and headers are installed,
- export CGO variables (`CGO_CFLAGS`, `CGO_LDFLAGS`, `PKG_CONFIG_PATH`).

## `DsnParseError: invalid scheme`

Cause: `sentry_dsn` is not a valid DSN URL.

Fix: set full DSN, e.g.:

```toml
sentry_dsn = "https://<public_key>@sentry.example.com/<project_id>"
```

## `failed to save config to disk: read-only file system`

Cause: config file mount is read-only.

Fix:

- mount `config.toml` as writable (`:rw`),
- verify file permissions on host.

## `docker save ... reference does not exist`

Cause: local image tag does not exist.

Fix:

```bash
docker images | grep media-server
docker build -t media-server:1.0.0 streamer
docker save media-server:1.0.0 -o media-server_1.0.0.tar
```

## Camera Scan Returns `429 too many concurrent scans`

Cause: `camera_scan_max_concurrent` limit reached.

Fix:

- wait for running scan completion, or
- increase `camera_scan_max_concurrent` in `config.toml`.

## Camera Scan Returns `invalid network range`

Cause:

- malformed range format, or
- range exceeds `camera_scan_max_hosts`, or
- non-private range when `camera_scan_private_only = true`.

Fix:

- use valid formats: `CIDR`, `single IP`, or `IP-IP` range;
- adjust limits in `config.toml` if needed.

## Camera Scan Returns `invalid camera_scan_common_port_ranges value ...`

Cause:

- invalid port range token in `camera_scan_common_port_ranges`.

Fix:

- use inclusive range format `start-end`, example: `["1000-11000"]`;
- both bounds must be within `1..65535`;
- `end` must be greater or equal to `start`.
