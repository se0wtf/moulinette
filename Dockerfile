# Stage 1: Build the Go binary
FROM golang:1.23-bookworm AS builder

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o moulinette ./cmd/moulinette

# Stage 2: Final image with runtime dependencies
FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    ca-certificates \
    curl \
    perl \
    && rm -rf /var/lib/apt/lists/*

# Install latest ExifTool from SourceForge (not apt — Bookworm ships 12.57,
# but DJI djmd protobuf decoding requires 13.05+)
# Note: exiftool.org download links redirect to SourceForge as of 2025.
RUN curl -fsSL "https://sourceforge.net/projects/exiftool/files/Image-ExifTool-13.69.tar.gz/download" \
    | tar xz -C /opt \
    && ln -s /opt/Image-ExifTool-13.69/exiftool /usr/local/bin/exiftool

COPY --from=builder /build/moulinette /usr/local/bin/moulinette

# Config and data directories
RUN mkdir -p /config /data /source /dest

WORKDIR /config

EXPOSE 8080

ENTRYPOINT ["moulinette", "-config", "/config/moulinette.yaml"]
CMD ["-serve"]
