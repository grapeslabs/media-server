# Media Server

Media Server is a Go-based RTSP ingestion and distribution service for production video systems.
It can:

- ingest RTSP camera streams,
- publish live HLS playlists and segments,
- expose RTSP restream mounts (source and transcoded),
- keep time-based HLS archives,
- generate downloadable MP4 clips from archives,
- send logs and performance telemetry to Sentry.

The service is built for long-running Linux deployments and supports both native (`systemd`) and Docker workflows.

## Features

- Multi-stream configuration via `config.toml`.
- Runtime stream management over HTTP API (`/api/v1/...`).
- HLS live + archive delivery.
- RTSP proxy and RTSP archive playback.
- Optional video/audio transcoding.
- Archive lifecycle and cleanup workers.
- Structured log levels with optional Sentry event forwarding and APM.

## Documentation

Public documentation set is under [`docs/`](docs/README.md):

- [Documentation Index](docs/README.md)
- [Installation (native dependencies + build)](docs/installation.md)
- [Deployment (systemd, Docker, image lifecycle)](docs/deployment.md)
- [Configuration Reference (`config.toml`)](docs/configuration.md)
- [API Reference](docs/api.md)
- [OpenAPI 3.0 Spec](docs/openapi.yaml)
- [Operations and Troubleshooting](docs/operations.md)

## Quick Start (Docker)

```bash
cd streamer
docker build -t media-server:1.0.0 .
docker run -d \
  --name media-server \
  --restart unless-stopped \
  -p 8554:8554 \
  -p 1111:1111 \
  -v /opt/media-server/config.toml:/app/config.toml:rw \
  -v /var/www:/var/www \
  media-server:1.0.0
```

Use [`streamer/config.example.toml`](streamer/config.example.toml) as a configuration example.

## Compatibility Notes

- Go module target: `go 1.25.x`.
- `go-astiav` requires FFmpeg 8.0.x.
- The provided Dockerfile builds FFmpeg `8.0.1` from source to match this requirement.

## Security Note

The management API currently has no built-in authentication/authorization.
For public or shared environments, protect it with:

- private networking or VPN,
- firewall rules,
- reverse proxy ACL/mTLS/auth.
