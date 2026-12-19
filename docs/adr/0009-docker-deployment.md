# Docker deployment with native resource limits

Moulinette is deployed as a Docker container on the NAS. Docker provides hard resource limits via `--cpus`, `--memory`, and `--pids-limit` flags or docker-compose `deploy.resources` settings. These are OS-level (cgroup) limits that constrain the entire process tree including ffmpeg subprocesses.

The YAML config still exposes soft limits (GOMAXPROCS, ffmpeg -threads) for fine-tuning within the container's hard limits. The web UI bind address and port are configurable (`web_bind`, `web_port`), defaulting to `0.0.0.0:8080` inside the container, mapped to localhost via Docker port mapping.

Temp files are written as siblings in destination directories (not a separate volume) to ensure atomic rename works within the same filesystem.

Considered: systemd service with cgroup limits (rejected — Docker is the user's deployment target), binary-only deployment (rejected — Docker simplifies dependency management for ffmpeg/exiftool).
