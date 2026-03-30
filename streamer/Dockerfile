# syntax=docker/dockerfile:1.7

FROM debian:trixie-slim AS ffmpeg-builder

WORKDIR /src

ARG FFMPEG_VERSION=8.0.1

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    wget \
    xz-utils \
    build-essential \
    git \
    pkg-config \
    nasm \
    yasm \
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
    libshaderc-dev \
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

COPY go.mod go.sum* ./
RUN go mod download

COPY . .

RUN go mod tidy
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/media_server ./main.go

FROM ffmpeg-builder AS runtime

WORKDIR /app

RUN mkdir -p /var/www
COPY --from=builder /out/media_server /app/media_server

RUN echo "/opt/ffmpeg/lib" > /etc/ld.so.conf.d/ffmpeg.conf && ldconfig

ENV PATH="/opt/ffmpeg/bin:${PATH}"

EXPOSE 8554 1111

ENTRYPOINT ["/app/media_server"]
