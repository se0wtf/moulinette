# Deployment Guide

## Prerequisites

- Docker Engine 24+ and Docker Compose v2+
- A source library of video files on the NAS
- (Optional) SSHFS mounted laptop directory for Resolve proxy destination

## Quick Start

```bash
# 1. Clone the repository
git clone https://github.com/se0wtf/moulinette.git
cd moulinette

# 2. Create config directory and copy example
mkdir -p config/luts
cp moulinette.yaml.example config/moulinette.yaml

# 3. Edit config/moulinette.yaml with your paths and camera models
#    Use ./scripts/survey-cameras.sh /path/to/source to discover
#    camera models and color modes in your library.

# 4. Create the source marker file
touch /path/to/source/library/.moulinette-source

# 5. Add your LUT files to config/luts/

# 6. Build and start
docker compose up -d --build

# 7. Access the web UI
#    Via SSH tunnel (recommended):
ssh -L 8080:127.0.0.1:8080 user@nas
#    Then open http://localhost:8080
```

## Configuration

Edit `config/moulinette.yaml`. Key sections:

### Source
```yaml
source:
  path: "/source"  # Inside container — maps to host path via volume
```

### Destination Libraries
```yaml
destination_libraries:
  - name: "immich"
    path: "/dest/immich"       # Inside container
    type: "normal"              # or "sshfs"
    container: "mp4"
```

### Rules
Rules match on **any exiftool field**. Run the survey script first:
```bash
./scripts/survey-cameras.sh /path/to/source/library
```

This outputs camera models and color modes found in your library. Use
these exact values in your rules:

```yaml
rules:
  - name: "GoPro → Immich"
    match:
      - Make: "GoPro"
        Model: "HERO13 Black"
    filter:
      match:
        - ColorMode: "GPLOG2"
          apply_lut: "./luts/gopro-gplog2.cube"
    destinations:
      - "immich"
```

## SSHFS Destination (Resolve Proxy)

The Resolve proxy library lives on your laptop. Mount it on the **host**
NAS, not inside the container:

```bash
# On the NAS host:
mkdir -p /mnt/sshfs/resolve
sshfs -o allow_other,user@laptop:/path/to/resolve /mnt/sshfs/resolve

# Verify the mount:
mount | grep sshfs
```

Then in `docker-compose.yml`, the volume maps it into the container:
```yaml
volumes:
  - /mnt/sshfs/resolve:/dest/resolve
```

And in `moulinette.yaml`:
```yaml
destination_libraries:
  - name: "zbk-resolve"
    path: "/dest/resolve"
    type: "sshfs"    # Triggers mount verification via /proc/self/mountinfo
    container: "mp4"
```

### SSHFS Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Destination shows OFFLINE | SSHFS not mounted on host | Mount it: `sshfs user@laptop:/path /mnt/sshfs/resolve` |
| Destination shows OFFLINE after host remount | Docker bind mount propagation | `docker compose restart` |
| Permission denied writing | SSHFS user mismatch | Use `allow_other` in sshfs options; ensure container user can write |
| Sync hangs on SSHFS dest | Stale mount | Unmount and remount on host, then `docker compose restart` |

## Resource Limits

Docker Compose applies hard limits via cgroups:

```yaml
deploy:
  resources:
    limits:
      cpus: "4"
      memory: 8G
      pids: 256
```

These constrain the entire process tree including ffmpeg subprocesses.
Adjust based on your NAS hardware. Soft limits (GOMAXPROCS, ffmpeg
`-threads`) can also be set in `moulinette.yaml` under `settings:`.

## Updating

```bash
cd moulinette
git pull
docker compose up -d --build
```

## Backup

Back up these paths:
- `config/` — your moulinette.yaml and LUT files
- Destination libraries — transcoded outputs (can be regenerated from source)

The source library is never modified (mounted read-only).

## Security

- The web UI has **no authentication**. Default bind is `127.0.0.1`
  (localhost only). Access via SSH tunnel.
- Do NOT expose port 8080 to the internet.
- The source library is mounted read-only (`:ro`).
- Config editing via web UI can change paths and trigger deletions —
  treat it as trusted input.

## Monitoring

```bash
# Container logs
docker compose logs -f

# Resource usage
docker stats moulinette

# Web UI: http://localhost:8080 (via SSH tunnel)
```
