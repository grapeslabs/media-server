# Deployment

This document describes production deployment options:

- secure native Linux service (`systemd`, dedicated user),
- Docker build/run,
- reusable Docker image (registry or `.tar`),
- Docker Compose.

## Directory Layout (Recommended)

```bash
sudo mkdir -p /opt/media-server
sudo mkdir -p /var/www/hls /var/www/archive /var/www/status
```

## Option A: Secure Native Service (`systemd`)

This setup runs the service as a dedicated non-root user with strict file permissions.

## 1. Create dedicated system user

```bash
id -u media-server >/dev/null 2>&1 || \
  sudo useradd --system --home /opt/media-server --create-home \
  --shell /usr/sbin/nologin --user-group media-server
```

## 2. Build and install binary

```bash
cd streamer
go build -trimpath -ldflags="-s -w" -o media_server ./main.go
sudo install -o root -g root -m 0755 media_server /usr/local/bin/media_server
```

## 3. Prepare config and writable data directories

```bash
sudo install -d -o media-server -g media-server -m 0750 /opt/media-server
sudo cp streamer/config.example.toml /opt/media-server/config.toml
sudo chown media-server:media-server /opt/media-server/config.toml
sudo chmod 0640 /opt/media-server/config.toml

sudo install -d -o media-server -g media-server -m 0750 /var/www/hls
sudo install -d -o media-server -g media-server -m 0750 /var/www/archive
sudo install -d -o media-server -g media-server -m 0750 /var/www/status
```

Important:

- API `add/update/del` writes back to `config.toml`, so it must be writable by service user.
- `output_dir`, `archive_dir`, and `status_file_dir` paths in config must point to directories writable by `media-server`.

## 4. Create service unit

Create `/etc/systemd/system/media_server.service`:

```ini
[Unit]
Description=Media Server Service
After=network.target

[Service]
Type=simple
User=media-server
Group=media-server
WorkingDirectory=/opt/media-server
ExecStart=/usr/local/bin/media_server
Restart=always
RestartSec=3
ExecReload=/bin/kill -HUP $MAINPID
UMask=0027
LimitNOFILE=65535
LimitNPROC=4096
StandardOutput=journal
StandardError=journal

Environment=CGO_CFLAGS=-I/usr/local/include
Environment=CGO_LDFLAGS=-L/usr/local/lib
Environment=PKG_CONFIG_PATH=/usr/local/lib/pkgconfig
Environment=LD_LIBRARY_PATH=/usr/local/lib

RuntimeDirectory=media-server
RuntimeDirectoryMode=0755
NoNewPrivileges=true
ProtectSystem=full
ProtectHome=true
ProtectControlGroups=true
ProtectKernelTunables=true
ProtectKernelModules=true
RestrictSUIDSGID=true
LockPersonality=true

ReadWritePaths=/opt/media-server
ReadWritePaths=/var/www/hls
ReadWritePaths=/var/www/archive
ReadWritePaths=/var/www/status

[Install]
WantedBy=multi-user.target
```

If you use `api_type = "unix"`, set in config:

```toml
api_unix_socket = "/run/media-server/videostream.sock"
```

## 5. Enable and start service

```bash
sudo systemctl daemon-reload
sudo systemctl enable media_server.service
sudo systemctl start media_server.service
sudo systemctl status media_server.service
```

Logs:

```bash
sudo journalctl -u media_server.service -f
```

## Optional: File Logging Instead of `journal`

Default recommendation is `journal`. If you need plain log files, edit the main unit file directly (`/etc/systemd/system/media_server.service`).

Create log directory:

```bash
sudo install -d -o media-server -g media-server -m 0750 /var/log/media-server
```

In `[Service]`, replace:

```ini
StandardOutput=journal
StandardError=journal
```

with:

```ini
StandardOutput=append:/var/log/media-server/media_server.log
StandardError=append:/var/log/media-server/media_server.log
ReadWritePaths=/var/log/media-server
Environment=MEDIA_LOG_STDOUT_PATH=/var/log/media-server/media_server.log
Environment=MEDIA_LOG_STDERR_PATH=/var/log/media-server/media_server.log
```

Apply changes:

```bash
sudo systemctl daemon-reload
sudo systemctl restart media_server.service
```

For UNIX-safe rotation, use `SIGHUP` reopen (configured in this unit via `ExecReload=/bin/kill -HUP $MAINPID`).

## Option B: Docker Build From Source

The project includes `streamer/Dockerfile` with multi-stage build:

- FFmpeg `8.0.1` compiled from source,
- Go `1.25.5`,
- runtime image with `media_server` binary.

Build:

```bash
cd streamer
docker build -t media-server:1.0.0 .
```

This Docker build uses the committed `go.mod` and `go.sum` files from the source tree.

Run:

```bash
docker run -d \
  --name media-server \
  --restart unless-stopped \
  -p 8554:8554 \
  -p 1111:1111 \
  -v /opt/media-server/config.toml:/app/config.toml:rw \
  -v /var/www:/var/www \
  media-server:1.0.0
```

Important:

- keep `/app/config.toml` writable (`:rw`) because API `add/update/del` persists changes;
- verify host permissions for mounted `/var/www/*` directories.

## Option C: Build Once, Deploy Anywhere (Ready Image)

## 1. Export image to tar

```bash
docker save media-server:1.0.0 -o media-server_1.0.0.tar
```

If you get `reference does not exist`, verify the image:

```bash
docker images | grep media-server
```

## 2. Import on target host

```bash
docker load -i media-server_1.0.0.tar
```

## 3. Run on target host

```bash
docker run -d \
  --name media-server \
  --restart unless-stopped \
  -p 8554:8554 \
  -p 1111:1111 \
  -v /opt/media-server/config.toml:/app/config.toml:rw \
  -v /var/www:/var/www \
  media-server:1.0.0
```

## Option D: Registry Workflow

```bash
docker tag media-server:1.0.0 registry.example.com/video/media-server:1.0.0
docker push registry.example.com/video/media-server:1.0.0
```

On target host:

```bash
docker pull registry.example.com/video/media-server:1.0.0
docker run -d \
  --name media-server \
  --restart unless-stopped \
  -p 8554:8554 \
  -p 1111:1111 \
  -v /opt/media-server/config.toml:/app/config.toml:rw \
  -v /var/www:/var/www \
  registry.example.com/video/media-server:1.0.0
```

## Option E: Docker Compose

Use provided [`streamer/docker-compose.yml`](../streamer/docker-compose.yml):

- `build:` tells Compose to build from the local `Dockerfile`;
- `image:` gives the build result the stable local tag `media-server:1.0.0`.

```bash
cd streamer
docker compose up --build -d
```

Reuse the current local image without rebuilding:

```bash
cd streamer
docker compose up -d
```

Rebuild from current sources without using build cache:

```bash
cd streamer
docker compose build --no-cache
```

Start the container after a clean rebuild:

```bash
cd streamer
docker compose up -d
```

Logs:

```bash
docker logs -f media-server
```
