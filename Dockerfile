# syntax=docker/dockerfile:1

# ---- Build stage ----
FROM golang:1.26-bookworm AS build
WORKDIR /src

# CGO is required by the mattn/go-sqlite3 driver.
COPY go.mod go.sum ./
COPY call-engine/go.mod call-engine/go.sum ./call-engine/
RUN go mod download

COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/sonicos ./cmd/sonicos

# ---- Runtime stage ----
FROM debian:bookworm-slim

# Runtime deps:
#  - ffmpeg/ffprobe: sticker, audio and media conversion
#  - python3 + edge-tts: !tts text-to-speech
#  - yt-dlp: !mp3/!mp4/!dl media downloads
#  - gallery-dl: !dl/!ig/!story images, carousels, and Instagram stories
#  - ca-certificates: outbound TLS (Supabase, WhatsApp, media sites)
#  - Node.js 22 + bgutil-ytdlp-pot-provider: YouTube PO-token support (may help with bot checks)
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates ffmpeg python3 python3-venv python3-dev libffi-dev \
    build-essential curl gnupg git \
    && curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

ENV VIRTUAL_ENV=/opt/venv
RUN python3 -m venv "$VIRTUAL_ENV"
ENV PATH="$VIRTUAL_ENV/bin:$PATH"

RUN pip install --no-cache-dir --upgrade pip setuptools wheel \
    && pip install --no-cache-dir --prefer-binary edge-tts "yt-dlp[default,curl-cffi]" gallery-dl bgutil-ytdlp-pot-provider

# bgutil PO-token provider (script mode). Tokens can help with bot checks, but
# do not guarantee access from datacenter IPs; some deployments need cookies.
RUN git clone --single-branch --branch 2.0.2 https://github.com/Brainicism/bgutil-ytdlp-pot-provider.git /opt/bgutil \
    && cd /opt/bgutil/server && npm ci && npx tsc

WORKDIR /app

COPY --from=build /out/sonicos /app/sonicos
COPY cmd/static/index.html /app/cmd/static/index.html
RUN mkdir -p /app/data

ENV DATABASE_DRIVER=sqlite3
ENV DATABASE_URL=file:./data/sonicos.db?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000
ENV BOT_PREFIX=!
ENV WORKERS=8
ENV QUEUE_SIZE=512
ENV COMMAND_TIMEOUT=300s
ENV LOG_LEVEL=info
ENV FFMPEG_PATH=ffmpeg
ENV BGUTIL_POT_HOME=/opt/bgutil/server
# Optional read-only bind mount for Netscape-format site cookies. Never bake
# cookie contents into the image; Railway can continue using COOKIES_B64.
ENV COOKIES_FILE=/run/secrets/media-cookies.txt

EXPOSE 8080

CMD ["/app/sonicos"]
