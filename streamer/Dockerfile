# syntax=docker/dockerfile:1.7

FROM debian:trixie-slim AS ffmpeg-builder

WORKDIR /src

ARG FFMPEG_VERSION=8.0.1

RUN mkdir -p /tmp && chmod 1777 /tmp \
    && apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    wget \
    xz-utils \
    build-essential \
    git \
    pkg-config \
    nasm \
    yasm \
    libssl-dev \
    libavcodec-dev \
    libavformat-dev \
    libavutil-dev \
    libswscale-dev \
    libswresample-dev \
    libx264-dev \
    libx265-dev \
    libnuma-dev \
    libvpx-dev \
    libmp3lame-dev \
    libopus-dev \
    libdav1d-dev \
    libaom-dev \
    libsrt-openssl-dev \
    libass-dev \
    libva-dev \
    libvdpau-dev \
    libwebp-dev \
    libxml2-dev \
    zlib1g-dev \
    && rm -rf /var/lib/apt/lists/* \
    && wget -q "https://ffmpeg.org/releases/ffmpeg-${FFMPEG_VERSION}.tar.xz" -O /tmp/ffmpeg.tar.xz \
    && tar -C /tmp -xf /tmp/ffmpeg.tar.xz \
    && rm -f /tmp/ffmpeg.tar.xz \
    && cd "/tmp/ffmpeg-${FFMPEG_VERSION}" \
    && ./configure \
      --prefix=/opt/ffmpeg \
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
      --enable-pic \
    && make -j"$(nproc)" \
    && make install \
    && find /opt/ffmpeg/lib -name '*.a' -delete \
    && rm -rf "/tmp/ffmpeg-${FFMPEG_VERSION}"

FROM ffmpeg-builder AS builder

WORKDIR /src

ARG GO_VERSION=1.25.5
ENV PATH="/usr/local/go/bin:${PATH}"
ENV CGO_CFLAGS="-I/opt/ffmpeg/include"
ENV CGO_LDFLAGS="-L/opt/ffmpeg/lib"
ENV PKG_CONFIG_PATH="/opt/ffmpeg/lib/pkgconfig"
ENV LD_LIBRARY_PATH="/opt/ffmpeg/lib"

RUN wget -q "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -O /tmp/go.tar.gz \
    && rm -rf /usr/local/go \
    && tar -C /usr/local -xzf /tmp/go.tar.gz \
    && rm -f /tmp/go.tar.gz

COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY . .

RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/media_server ./main.go

FROM debian:trixie-slim AS runtime

WORKDIR /app

RUN mkdir -p /tmp && chmod 1777 /tmp \
    && apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    libx264-164 \
    libx265-215 \
    libvpx9 \
    libmp3lame0 \
    libopus0 \
    libdav1d7 \
    libaom3 \
    libsrt1.5-openssl \
    libass9 \
    libva2 \
    libva-drm2 \
    libva-x11-2 \
    libvdpau1 \
    libwebp7 \
    libwebpmux3 \
    libxml2 \
    zlib1g \
    libnuma1 \
    libxcb1 \
    libx11-6 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /out/media_server /app/media_server

COPY --from=ffmpeg-builder /opt/ffmpeg/lib /usr/local/lib
COPY --from=ffmpeg-builder /opt/ffmpeg/bin /usr/local/bin

RUN ldconfig

RUN useradd -r -s /bin/false appuser && \
    mkdir -p /var/www && \
    chown appuser:appuser /var/www /app/media_server
USER appuser

EXPOSE 8554 1111

ENTRYPOINT ["/app/media_server"]
