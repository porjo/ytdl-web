# Build stage
FROM golang:1.26-alpine AS build-env

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o ytdl-web .

# Final stage
FROM alpine:3.21

ARG YTDLP_VERSION=2026.10.21

RUN apk add --no-cache ca-certificates curl python3 ffmpeg deno && \
    curl -fsSL "https://github.com/yt-dlp/yt-dlp/releases/download/${YTDLP_VERSION}/yt-dlp" \
        -o /usr/local/bin/yt-dlp && \
    chmod a+rx /usr/local/bin/yt-dlp

RUN addgroup -S ytdl && adduser -S -G ytdl -h /home/ytdl ytdl && mkdir -p /home/ytdl && chown ytdl:ytdl /home/ytdl

WORKDIR /app/ytdl-web
COPY --from=build-env /src/ytdl-web /app/ytdl-web/ytdl-web
COPY --from=build-env /src/html /app/ytdl-web/html
RUN mkdir -p /app/ytdl-web/html/dl && chown -R ytdl:ytdl /app/ytdl-web

USER ytdl

ENTRYPOINT ["/app/ytdl-web/ytdl-web"]
CMD ["-cmd", "/usr/local/bin/yt-dlp", "-sponsorBlock"]
