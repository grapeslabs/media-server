#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_VERSION="1.25.5"
FFMPEG_VERSION="8.0.1"
GO_TARBALL="go${GO_VERSION}.linux-amd64.tar.gz"
GO_URLS=(
  "https://go.dev/dl/${GO_TARBALL}"
  "https://dl.google.com/go/${GO_TARBALL}"
  "https://storage.googleapis.com/golang/${GO_TARBALL}"
)
FFMPEG_TARBALL="ffmpeg-${FFMPEG_VERSION}.tar.xz"
FFMPEG_URLS=(
  "https://ffmpeg.org/releases/${FFMPEG_TARBALL}"
  "https://github.com/FFmpeg/FFmpeg/archive/refs/tags/n${FFMPEG_VERSION}.tar.gz"
  "https://codeload.github.com/FFmpeg/FFmpeg/tar.gz/refs/tags/n${FFMPEG_VERSION}"
)
BUILD_DIR="/tmp/media_server_build"

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "This script is for Linux only."
  exit 1
fi

# Ensure admin binaries like ldconfig are reachable in non-login shells.
export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH}"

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

resolve_ldconfig() {
  local candidate=""
  if candidate="$(command -v ldconfig 2>/dev/null)"; then
    if [[ -x "${candidate}" ]]; then
      echo "${candidate}"
      return 0
    fi
  fi
  for candidate in /usr/sbin/ldconfig /sbin/ldconfig; do
    if [[ -x "${candidate}" ]]; then
      echo "${candidate}"
      return 0
    fi
  done
  return 1
}

fetch_curl() {
  local url="$1"
  local out="$2"
  curl --fail --location --silent --show-error \
    --connect-timeout 10 --retry 5 --retry-delay 2 --retry-all-errors \
    "$url" -o "$out"
}

fetch_wget() {
  local url="$1"
  local out="$2"
  wget --tries=5 --timeout=30 -O "$out" "$url"
}

fetch() {
  local url="$1"
  local out="$2"

  if need_cmd curl; then
    if fetch_curl "$url" "$out" 2>/dev/null; then
      return 0
    fi
    if curl -4 --fail --location --silent --show-error \
      --connect-timeout 10 --retry 5 --retry-delay 2 --retry-all-errors \
      "$url" -o "$out" 2>/dev/null; then
      return 0
    fi
  fi

  if need_cmd wget; then
    if fetch_wget "$url" "$out" >/dev/null 2>&1; then
      return 0
    fi
    if wget -4 --tries=5 --timeout=30 -O "$out" "$url" >/dev/null 2>&1; then
      return 0
    fi
  fi

  return 1
}

fetch_any() {
  local out="$1"
  shift
  local url=""

  for url in "$@"; do
    [[ -n "${url}" ]] || continue
    echo "Downloading from ${url}..."
    if fetch "${url}" "${out}"; then
      return 0
    fi
    echo "Download failed from ${url}."
  done

  return 1
}

APT_OPTS=()
APT_SOURCE_FILE=""
SRT_DEV_PACKAGE=""

cleanup_tmp_apt_sources() {
  if [[ -n "${APT_SOURCE_FILE}" && -f "${APT_SOURCE_FILE}" ]]; then
    rm -f "${APT_SOURCE_FILE}"
  fi
}

prepare_official_apt_sources() {
  if [[ ! -r /etc/os-release ]]; then
    return 1
  fi

  local distro_id=""
  local distro_codename=""
  # shellcheck disable=SC1091
  . /etc/os-release
  distro_id="${ID:-}"
  distro_codename="${VERSION_CODENAME:-${UBUNTU_CODENAME:-}}"

  if [[ -z "${distro_codename}" ]]; then
    return 1
  fi

  APT_SOURCE_FILE="$(mktemp)"

  case "${distro_id}" in
    debian)
      cat >"${APT_SOURCE_FILE}" <<EOF
deb http://deb.debian.org/debian ${distro_codename} main contrib non-free non-free-firmware
deb http://deb.debian.org/debian ${distro_codename}-updates main contrib non-free non-free-firmware
deb http://security.debian.org/debian-security ${distro_codename}-security main contrib non-free non-free-firmware
EOF
      ;;
    ubuntu)
      cat >"${APT_SOURCE_FILE}" <<EOF
deb http://archive.ubuntu.com/ubuntu ${distro_codename} main restricted universe multiverse
deb http://archive.ubuntu.com/ubuntu ${distro_codename}-updates main restricted universe multiverse
deb http://archive.ubuntu.com/ubuntu ${distro_codename}-backports main restricted universe multiverse
deb http://security.ubuntu.com/ubuntu ${distro_codename}-security main restricted universe multiverse
EOF
      ;;
    *)
      return 1
      ;;
  esac

  return 0
}

apt_cache_show() {
  apt-cache "${APT_OPTS[@]}" show "$1" >/dev/null 2>&1
}

pick_first_available_package() {
  local pkg=""

  for pkg in "$@"; do
    if apt_cache_show "${pkg}"; then
      echo "${pkg}"
      return 0
    fi
  done

  return 1
}

apt_update_prepare() {
  trap cleanup_tmp_apt_sources EXIT

  if run_root apt-get update; then
    return 0
  fi

  echo "apt-get update failed. Retrying with IPv4..."
  if run_root apt-get -o Acquire::ForceIPv4=true update; then
    APT_OPTS=(-o Acquire::ForceIPv4=true)
    return 0
  fi

  echo "apt-get update still failing. Retrying with temporary official distro repositories..."
  if ! prepare_official_apt_sources; then
    echo "Failed to prepare fallback apt sources from /etc/os-release."
    return 1
  fi

  APT_OPTS=(
    -o Acquire::ForceIPv4=true
    -o Dir::Etc::sourcelist="${APT_SOURCE_FILE}"
    -o Dir::Etc::sourceparts=-
    -o APT::Get::List-Cleanup=0
  )
  run_root apt-get "${APT_OPTS[@]}" update
}

if ! need_cmd apt-get; then
  echo "apt-get not found. This script supports Debian/Ubuntu."
  exit 1
fi

if [[ -n "${GO_DOWNLOAD_URLS:-}" ]]; then
  GO_URLS=()
  while IFS= read -r url; do
    url="${url#"${url%%[![:space:]]*}"}"
    url="${url%"${url##*[![:space:]]}"}"
    if [[ -n "${url}" ]]; then
      GO_URLS+=("${url}")
    fi
  done < <(printf '%s' "${GO_DOWNLOAD_URLS}" | tr ',' '\n')
fi

if [[ "${#GO_URLS[@]}" -eq 0 ]]; then
  echo "No Go download URLs configured. Set GO_DOWNLOAD_URLS or use default mirrors."
  exit 1
fi

if [[ -n "${FFMPEG_DOWNLOAD_URLS:-}" ]]; then
  FFMPEG_URLS=()
  while IFS= read -r url; do
    url="${url#"${url%%[![:space:]]*}"}"
    url="${url%"${url##*[![:space:]]}"}"
    if [[ -n "${url}" ]]; then
      FFMPEG_URLS+=("${url}")
    fi
  done < <(printf '%s' "${FFMPEG_DOWNLOAD_URLS}" | tr ',' '\n')
fi

if [[ "${#FFMPEG_URLS[@]}" -eq 0 ]]; then
  echo "No FFmpeg download URLs configured. Set FFMPEG_DOWNLOAD_URLS or use default mirrors."
  exit 1
fi

if ! apt_update_prepare; then
  echo "apt-get update failed in all modes."
  exit 1
fi

INSTALL_PACKAGES=(
  build-essential git nasm yasm pkg-config curl wget ca-certificates xz-utils libc-bin
  libssl-dev
  libavcodec-dev libavformat-dev libavutil-dev libswscale-dev libswresample-dev
  libx264-dev libx265-dev libnuma-dev libvpx-dev libmp3lame-dev
  libopus-dev libdav1d-dev libaom-dev libass-dev
  libva-dev libvdpau-dev libwebp-dev libxml2-dev zlib1g-dev
)

if SRT_DEV_PACKAGE="$(pick_first_available_package libsrt-openssl-dev libsrt-gnutls-dev)"; then
  INSTALL_PACKAGES+=("${SRT_DEV_PACKAGE}")
else
  echo "SRT development package is not available in apt sources; FFmpeg will be built without libsrt."
fi

run_root_env DEBIAN_FRONTEND=noninteractive apt-get "${APT_OPTS[@]}" install -y "${INSTALL_PACKAGES[@]}"

if ! need_cmd nasm; then
  echo "nasm is required for ffmpeg x86 assembly build, but it was not found after install."
  exit 1
fi

LDCONFIG_BIN="$(resolve_ldconfig || true)"
if [[ -z "${LDCONFIG_BIN}" ]]; then
  echo "ldconfig not found in PATH; retrying after libc-bin install..."
  run_root_env DEBIAN_FRONTEND=noninteractive apt-get "${APT_OPTS[@]}" install -y libc-bin
  LDCONFIG_BIN="$(resolve_ldconfig || true)"
fi
if [[ -z "${LDCONFIG_BIN}" ]]; then
  echo "ldconfig not found. Expected /usr/sbin/ldconfig or /sbin/ldconfig."
  exit 1
fi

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
  if ! fetch_any "${BUILD_DIR}/${GO_TARBALL}" "${GO_URLS[@]}"; then
    echo "Failed to download ${GO_TARBALL} from all configured mirrors."
    printf 'Tried URL: %s\n' "${GO_URLS[@]}"
    exit 1
  fi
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
  run_root "${LDCONFIG_BIN}"

  if ! fetch_any "${BUILD_DIR}/${FFMPEG_TARBALL}" "${FFMPEG_URLS[@]}"; then
    echo "Failed to download FFmpeg source from all configured mirrors."
    printf 'Tried URL: %s\n' "${FFMPEG_URLS[@]}"
    exit 1
  fi
  rm -rf "${BUILD_DIR}/ffmpeg-src"
  mkdir -p "${BUILD_DIR}/ffmpeg-src"
  tar -C "${BUILD_DIR}/ffmpeg-src" --strip-components=1 -xf "${BUILD_DIR}/${FFMPEG_TARBALL}"
  pushd "${BUILD_DIR}/ffmpeg-src" >/dev/null
  FFMPEG_CONFIGURE_FLAGS=(
    --prefix=/usr/local
    --enable-gpl
    --enable-libx264
    --enable-libx265
    --enable-libmp3lame
    --enable-libopus
    --enable-libdav1d
    --enable-libaom
    --enable-libass
    --enable-libwebp
    --enable-libvpx
    --enable-shared
    --disable-static
    --disable-doc
    --disable-debug
    --enable-pic
  )
  if [[ -n "${SRT_DEV_PACKAGE}" ]]; then
    if pkg-config --exists "srt >= 1.3.0"; then
      FFMPEG_CONFIGURE_FLAGS+=(--enable-libsrt)
    else
      echo "SRT development package was installed but pkg-config could not resolve srt; building FFmpeg without libsrt."
    fi
  fi
  ./configure "${FFMPEG_CONFIGURE_FLAGS[@]}"
  make -j"$(nproc)"
  run_root make install
  run_root "${LDCONFIG_BIN}"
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
