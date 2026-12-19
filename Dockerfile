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

# Install latest ExifTool from exiftool.org (not apt — Bookworm ships 12.57,
# but DJI djmd protobuf decoding requires 13.05+)
RUN curl -fsSL https://exiftool.org/Image-ExifTool-13.25.tar.gz \
    | tar xz -C /opt \
    && ln -s /opt/Image-ExifTool-13.25/exiftool /usr/local/bin/exiftool

COPY --from=builder /build/moulinette /usr/local/bin/moulinette

# Config and data directories
RUN mkdir -p /config /data /source /dest

WORKDIR /config

EXPOSE 8080

ENTRYPOINT ["moulinette"]
CMD ["-serve", "-config", "/config/moulinette.yaml"]
