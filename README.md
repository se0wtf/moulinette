# Moulinette

A video library transcoding pipeline. Mirrors a source library of camera footage (GoPro, DJI, iPhone) to N destination libraries, transcoding per declarative YAML rules while preserving metadata and folder structure.

## Use case

- **Source**: Raw footage on a NAS (GoPro, DJI, iPhone, etc.)
- **Immich library**: HEVC 1080p with LUT applied for log footage (GP-Log, D-Log, Apple Log)
- **Resolve proxy library**: HEVC 1080p without LUT, for grading in DaVinci Resolve

## Quick start

```bash
# 1. Survey your camera library to build the rule matrix
./scripts/survey-cameras.sh /path/to/source/library

# 2. Create config directory and marker file
mkdir -p config/luts
touch /path/to/source/library/.moulinette-source

# 3. Copy and edit the config
cp moulinette.yaml.example config/moulinette.yaml
# Edit paths, camera models, LUTs

# 4. For SSHFS destinations: mount on the HOST first
#    sshfs -o allow_other user@laptop:/path/to/resolve /mnt/sshfs/resolve

# 5. Deploy with Docker
docker compose up -d

# 6. Access the web UI
# Via SSH tunnel: ssh -L 8080:127.0.0.1:8080 user@nas
# Then open http://localhost:8080
```

## How it works

1. **Manual sync**: Click the sync button in the web UI (or run `moulinette sync`). No filesystem watcher — you control when sync happens. Don't modify the source library during sync.
2. **Scan**: Moulinette scans the source library and each online destination library. SSHFS destinations are verified via `/proc/self/mountinfo` before scanning.
3. **Diff**: Computes path/filename differences. Files in source but not dest → transcode. Files in dest but not source → delete (with safeguards).
4. **Match**: For each source file and each destination, the first matching rule wins. Rules match on exiftool metadata fields and apply filters (color profile → LUT, ISO → denoise) on top of default transcode params. Unmatched videos are skipped (default) or get the default transcode (`transcode_only_matched: false`).
5. **Transcode**: ffmpeg transcodes with the resolved parameters. Atomic writes (sibling temp file + rename) prevent partial outputs.
6. **Metadata**: ExifTool 13.05+ detects log profiles. ffmpeg preserves metadata, timecode, and frame rate for Resolve relinking.

## Configuration

See [`moulinette.yaml.example`](./moulinette.yaml.example) for the full schema. Key concepts:

- **Destination libraries**: Named targets with path, type (`normal`/`sshfs`), and container format
- **Default block**: Base transcode params and destinations, inherited by all rules
- **Rules**: Match on any exiftool metadata field (`Make`, `Model`, `ColorMode`, `ISO`, etc.). First matching rule per destination wins. Each rule has `match` (exiftool field conditions), `filter` (conditional actions like `apply_lut`, `apply_noise_reduction`), and `destinations` (target list).
- **Filters**: Conditional actions using generic exiftool fields — `ColorMode: "GPLOG2"` → `apply_lut`, `ISO: "800+"` → `apply_noise_reduction`. Multiple filters can apply to the same video.
- **`transcode_only_matched`**: When `true` (default), unmatched videos are skipped. Set to `false` to apply default transcode to unmatched videos.

## Safety

- **Deletion safeguards**: Library identity marker (`.moulinette-source`), overlapping root rejection, incomplete scan suppression, mass deletion threshold
- **Atomic writes**: Sibling temp file + rename prevents partial outputs and EXDEV cross-device errors
- **SSHFS isolation**: Mount identity verification via `/proc/self/mountinfo`, scan/write timeouts, per-destination transcode isolation
- **Log profile detection**: Three states (known/unknown/failure). Unknown or failure blocks transcoding — never silently falls back to Rec.709
- **Basename collisions**: Files sharing a basename with different extensions are logged and skipped

## Implementation

See [`docs/implementation-plan.md`](docs/implementation-plan.md) for the phased implementation plan with acceptance criteria for each phase.

## Architecture decisions

See [`docs/adr/`](./docs/adr/) for the full decision record:

| ADR | Decision |
|---|---|
| [0001](docs/adr/0001-go-single-binary.md) | Go single binary, HTMX embedded frontend |
| [0002](docs/adr/0002-path-diff-no-database.md) | Path/filename diff, manual sync, no database |
| [0003](docs/adr/0003-port-metadata-parsers-to-go.md) | ExifTool 13.05+ subprocess for log profile detection |
| [0004](docs/adr/0004-sshfs-for-remote-destination.md) | SSHFS mount for laptop destination |
| [0005](docs/adr/0005-no-distributed-transcoding-agent.md) | No distributed transcoding agent |
| [0006](docs/adr/0006-deletion-safeguards.md) | Deletion safeguards, collision skip, sibling temp files |
| [0007](docs/adr/0007-sshfs-destination-handling.md) | Mount identity verification, timeouts, isolation |
| [0008](docs/adr/0008-yaml-schema-per-destination-matching.md) | Per-destination rule matching with camera-level filters |
| [0009](docs/adr/0009-docker-deployment.md) | Docker deployment with native resource limits |
| [0010](docs/adr/0010-docker-image-debian-slim.md) | Debian slim image with latest ExifTool from exiftool.org |

## Project structure

```
moulinette/
├── cmd/moulinette/          # Entry point
├── internal/
│   ├── config/              # YAML config parsing & validation
│   ├── metadata/            # ExifTool subprocess, log profile detection
│   ├── sync/                # Scan, diff, plan (pure functions)
│   ├── transcode/           # ffmpeg subprocess, atomic writes
│   ├── server/              # HTTP server, HTMX handlers, SSE
│   └── web/                 # Embedded HTML templates
├── scripts/
│   └── survey-cameras.sh    # Camera/color mode survey tool
├── docs/adr/                # Architecture decision records
├── GLOSSARY.md              # Domain vocabulary
├── Dockerfile
├── docker-compose.yml
└── moulinette.yaml.example
```

## License

MIT
