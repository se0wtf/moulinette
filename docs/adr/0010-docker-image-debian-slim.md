# Docker image: debian:bookworm-slim with latest ExifTool

The Docker image uses `debian:bookworm-slim` as the base with a multi-stage build. The final image contains the Go binary, ffmpeg, ExifTool, and CA certificates (~200MB).

**ExifTool is downloaded from exiftool.org, not installed via apt.** Debian Bookworm ships ExifTool 12.57, but DJI `djmd` protobuf decoding requires 13.05+. The Dockerfile downloads and installs the latest stable release (currently 13.25).

Debian slim is chosen over Alpine for reliable ffmpeg packages (musl libc compatibility issues with some media tools).

Temp files are written as siblings in destination directories (not a separate /data volume) to avoid EXDEV cross-device rename failures.

Considered: Alpine base (rejected — musl libc issues with media tools), Debian-packaged ExifTool (rejected — version 12.57 lacks DJI protobuf support), host-mounted tools (rejected — adds host dependency management complexity).
