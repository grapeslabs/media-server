#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_VERSION="1.25.5"
FFMPEG_VERSION="8.0.1"
GO_TARBALL="go${GO_VERSION}.linux-amd64.tar.gz"
GO_URL="https://go.dev/dl/${GO_TARBALL}"
FFMPEG_TARBALL="ffmpeg-${FFMPEG_VERSION}.tar.xz"
FFMPEG_URL="https://ffmpeg.org/releases/${FFMPEG_TARBALL}"
BUILD_DIR="/tmp/media_server_build"

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "This script is for Linux only."
  exit 1
fi

SUDO=""
if [[ "${EUID}" -ne 0 ]]; then
  SUDO="sudo"
fi

run_root() {
  if [[ -n "${SUDO}" ]]; then
    ${SUDO} "$@"
  else
    "$@"
  fi
}

run_root_env() {
  if [[ -n "${SUDO}" ]]; then
    ${SUDO} env "$@"
  else
    env "$@"
  fi
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1
}

fetch() {
  local url="$1"
  local out="$2"
  curl -fsSL "$url" -o "$out"
}

if ! need_cmd apt-get; then
  echo "apt-get not found. This script supports Debian/Ubuntu."
  exit 1
fi

run_root apt-get update
run_root_env DEBIAN_FRONTEND=noninteractive apt-get install -y \
  build-essential git yasm pkg-config curl ca-certificates xz-utils \
  libavcodec-dev libavformat-dev libavutil-dev libswscale-dev libswresample-dev \
  libx264-dev libx265-dev libnuma-dev libvpx-dev libmp3lame-dev \
  libopus-dev libdav1d-dev libaom-dev libsrt-openssl-dev libshaderc-dev libass-dev \
  libva-dev libvdpau-dev libwebp-dev libxml2-dev zlib1g-dev

mkdir -p "$BUILD_DIR"

GO_OK=0
GO_BIN=""
if [[ -x /usr/local/go/bin/go ]]; then
  GO_BIN="/usr/local/go/bin/go"
elif need_cmd go; then
  GO_BIN="$(command -v go)"
fi

if [[ -n "${GO_BIN}" ]]; then
  GO_VER="$("$GO_BIN" version | awk '{print $3}' | sed 's/^go//')"
  if [[ "${GO_VER}" == "${GO_VERSION}" ]]; then
    GO_OK=1
  fi
fi

if [[ "${GO_OK}" -ne 1 ]]; then
  echo "Installing Go ${GO_VERSION}..."
  fetch "${GO_URL}" "${BUILD_DIR}/${GO_TARBALL}"
  run_root rm -rf /usr/local/go
  run_root tar -C /usr/local -xzf "${BUILD_DIR}/${GO_TARBALL}"
fi

export PATH="/usr/local/go/bin:${PATH}"

FFMPEG_OK=0
if [[ -x /usr/local/bin/ffmpeg ]]; then
  FFMPEG_SHARED_OK=0
  if ls /usr/local/lib/libavutil.so* >/dev/null 2>&1; then
    FFMPEG_SHARED_OK=1
  fi
  if /usr/local/bin/ffmpeg -version 2>/dev/null | head -n 1 | grep -q "ffmpeg version ${FFMPEG_VERSION}"; then
    if [[ "${FFMPEG_SHARED_OK}" -eq 1 ]]; then
      FFMPEG_OK=1
    fi
  fi
fi

if [[ "${FFMPEG_OK}" -ne 1 ]]; then
  echo "Building ffmpeg ${FFMPEG_VERSION}..."
  run_root rm -rf /usr/local/bin/ffmpeg /usr/local/bin/ffprobe /usr/local/bin/ffplay
  run_root rm -rf /usr/local/lib/libav* /usr/local/include/libav* /usr/local/lib/pkgconfig/libav*
  run_root ldconfig

  fetch "${FFMPEG_URL}" "${BUILD_DIR}/${FFMPEG_TARBALL}"
  rm -rf "${BUILD_DIR}/ffmpeg-${FFMPEG_VERSION}"
  tar -C "${BUILD_DIR}" -xf "${BUILD_DIR}/${FFMPEG_TARBALL}"
  pushd "${BUILD_DIR}/ffmpeg-${FFMPEG_VERSION}" >/dev/null
  ./configure --prefix=/usr/local --enable-gpl \
    --enable-libx264 --enable-libx265 \
    --enable-libmp3lame --enable-libopus --enable-libdav1d --enable-libaom \
    --enable-libsrt --enable-libass --enable-libwebp --enable-libvpx \
    --enable-shared --disable-static --disable-doc --disable-debug --enable-pic
  make -j"$(nproc)"
  run_root make install
  run_root ldconfig
  popd >/dev/null
fi

export CGO_CFLAGS="-I/usr/local/include"
export CGO_LDFLAGS="-L/usr/local/lib"
export PKG_CONFIG_PATH="/usr/local/lib/pkgconfig:${PKG_CONFIG_PATH:-}"

pushd "${ROOT_DIR}/streamer" >/dev/null
go mod download
go build -o "${ROOT_DIR}/media_server" ./main.go
popd >/dev/null

echo "Built: ${ROOT_DIR}/media_server"
