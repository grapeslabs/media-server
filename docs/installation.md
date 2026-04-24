# Installation

This guide covers native installation from source (without Docker).

## Supported Environment

- Linux x86_64 (Debian/Ubuntu recommended)
- Go `1.25.x`
- FFmpeg `8.0.x` with shared libraries (required by `go-astiav`)

## Quick Install Script (Recommended)

From the project root, you can run:

```bash
./build.sh
```

This script:

- installs build prerequisites via `apt-get`;
- installs Go `1.25.5` to `/usr/local/go` if missing;
- builds and installs FFmpeg `8.0.1` to `/usr/local` with shared libraries;
- builds the server binary and writes it to `./media_server` in the project root.

Re-running the script is safe; it will only reinstall missing components and rebuild the binary.

## 1. Install Build Toolchain

```bash
sudo apt-get update
sudo apt-get install -y --no-install-recommends \
  ca-certificates wget xz-utils \
  build-essential git yasm pkg-config \
  gcc g++ make nasm \
  libssl-dev \
  libavcodec-dev libavformat-dev libavutil-dev libswscale-dev libswresample-dev \
  libx264-dev libx265-dev libnuma-dev libvpx-dev libmp3lame-dev \
  libopus-dev libdav1d-dev libaom-dev libsrt-openssl-dev libass-dev \
  libva-dev libvdpau-dev libwebp-dev libxml2-dev zlib1g-dev
```

If your Debian/Ubuntu release does not provide `libsrt-openssl-dev`, use the distro-provided SRT development package instead (for example `libsrt-gnutls-dev`). The bundled `build.sh` detects this automatically and only enables `--enable-libsrt` when `pkg-config` can resolve `srt`.

## 2. Install Go 1.25.x

```bash
wget https://go.dev/dl/go1.25.5.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.25.5.linux-amd64.tar.gz
rm -f go1.25.5.linux-amd64.tar.gz

echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.profile
source ~/.profile
go version
```

## 3. Build and Install FFmpeg 8.0.x

`go-astiav` is tied to FFmpeg 8.0.x, so use a matching build.

```bash
wget https://ffmpeg.org/releases/ffmpeg-8.0.1.tar.xz
tar -xf ffmpeg-8.0.1.tar.xz
cd ffmpeg-8.0.1

./configure \
  --prefix=/usr/local \
  --enable-gpl \
  --enable-libx264 \
  --enable-libx265 \
  --enable-libmp3lame \
  --enable-libopus \
  --enable-libdav1d \
  --enable-libaom \
  --enable-libsrt \
  --enable-libass \
  --enable-libwebp \
  --enable-libvpx \
  --enable-shared \
  --disable-static \
  --disable-doc \
  --disable-debug \
  --enable-pic

make -j"$(nproc)"
sudo make install
sudo ldconfig

/usr/local/bin/ffmpeg -version
```

## 4. Export CGO Environment

```bash
export CGO_CFLAGS="-I/usr/local/include"
export CGO_LDFLAGS="-L/usr/local/lib"
export PKG_CONFIG_PATH="/usr/local/lib/pkgconfig:${PKG_CONFIG_PATH}"
export LD_LIBRARY_PATH="/usr/local/lib:${LD_LIBRARY_PATH}"
```

To persist these variables, add them to `/etc/environment`, shell profile, or your service unit environment.

## 5. Build Media Server

```bash
cd streamer
go mod download
go mod verify
go build -trimpath -ldflags="-s -w" -o media_server ./main.go
```

Use the committed `go.mod` and `go.sum` pair that belongs to the release you are building.

## 6. First Run

```bash
./media_server
```

Behavior on first run:

- if `config.toml` does not exist, it is created with defaults;
- if `config.toml` is empty, defaults are written;
- invalid top-level config stops startup;
- invalid `[[streams]]` blocks are skipped (service still starts with valid streams).

## Config Example

Use [`streamer/config.example.toml`](../streamer/config.example.toml) as the starting point for production configuration.
