# Implementation Plan

This document maps implementation phases to the ADRs they realize, with explicit acceptance criteria for each phase. A phase is done when all its acceptance criteria pass.

## How to verify ADRs are consistent

Before starting each phase, check:

1. **No contradictions**: Read all ADRs referenced by the phase. Confirm they don't contradict each other or the YAML schema.
2. **Acceptance criteria are testable**: Each criterion must be verifiable by running code, not by reading docs.
3. **Dependencies are met**: Prior phases' acceptance criteria must all pass before starting.

## Phase overview

```
Phase 1: Foundation          → ADR 0001, 0003, 0008, 0010
Phase 2: Sync Engine         → ADR 0002, 0006, 0007, 0008
Phase 3: Transcode Executor  → ADR 0003, 0006
Phase 4: Web UI              → ADR 0001, 0009
Phase 5: Docker & Deploy     → ADR 0009, 0010
```

---

## Phase 1: Foundation

**ADRs**: 0001 (Go binary), 0003 (ExifTool), 0008 (YAML schema), 0010 (Docker image)

**Goal**: Project compiles. Config loads and validates. ExifTool subprocess works. Survey script produces correct output on real data.

### Tasks

1. `go mod init github.com/se0wtf/moulinette` + project structure (`cmd/moulinette/`, `internal/config/`, `internal/metadata/`)
2. YAML config parsing into Go structs (all fields from `moulinette.yaml.example`)
3. Config validation (required fields, destination references, LUT file existence, overlapping paths)
4. ExifTool subprocess wrapper (`internal/metadata/exiftool.go`)
5. Test survey script on real camera data

### Acceptance criteria

- [ ] `go build ./...` succeeds with zero errors
- [ ] `moulinette -config moulinette.yaml.example -validate` exits 0 (valid config)
- [ ] `moulinette -config /dev/null -validate` exits 1 with clear error (invalid config detected)
- [ ] Config with destination referencing undefined name → validation error naming the bad reference
- [ ] Config with overlapping source/dest paths → validation error
- [ ] Config with missing LUT file → validation error naming the missing file
- [ ] `exiftool -ver` subprocess returns version string (wrapper works)
- [ ] ExifTool extraction on a real GoPro file returns `Make`, `Model`, and color mode field
- [ ] ExifTool extraction on a real DJI file returns color mode (requires ExifTool 13.05+)
- [ ] ExifTool extraction on a real iPhone file returns color primaries/transfer characteristics
- [ ] `survey-cameras.sh` runs on real data without crashing, produces grouped camera/color output
- [ ] Survey output matches what the rule engine expects (same field names)

---

## Phase 2: Sync Engine

**ADRs**: 0002 (path diff, manual sync), 0006 (deletion safeguards), 0007 (SSHFS handling), 0008 (rule matching)

**Goal**: Given a source and destination library, produce a correct sync plan (what to transcode, what to delete, what to skip). Plan is a pure function — no side effects.

### Tasks

1. Directory scanner (`internal/sync/scanner.go`) — walk source and dest, collect file lists
2. Mount identity verification (`internal/sync/mount.go`) — check `/proc/self/mountinfo` for sshfs destinations
3. Source marker check (`.moulinette-source` file existence)
4. Path diff engine (`internal/sync/diff.go`) — compute files to transcode, files to delete
5. Basename collision detection — same basename, different extensions → skip both
6. Rule matching engine (`internal/sync/matcher.go`) — generic exiftool field matching, per-destination first-match
7. Filter resolution — apply matching filters (LUT, denoise) on top of default params
8. Plan output (`internal/sync/plan.go`) — structured plan with per-file, per-destination decisions
9. Dry-run CLI command — print plan without executing

### Acceptance criteria

- [ ] Scanner walks a directory tree and returns correct file list (handles spaces, accents, brackets in paths)
- [ ] Scanner skips non-video files and symlinks
- [ ] Scanner creates empty directory entries for mirroring
- [ ] Mount check: sshfs destination not mounted → marked offline, sync skips it
- [ ] Mount check: sshfs destination mounted → marked online
- [ ] Mount check: normal destination path exists → marked online
- [ ] Mount check: normal destination path missing → marked offline
- [ ] Source marker missing → sync aborts with error
- [ ] Source marker present → sync proceeds
- [ ] Diff: file in source, not in dest → planned for transcode
- [ ] Diff: file in dest, not in source → planned for deletion
- [ ] Diff: file in both → no action
- [ ] Diff: incomplete scan (unreadable subdir) → deletion phase suppressed
- [ ] Collision: `clip.mov` + `clip.mp4` in same dir → both skipped with error logged
- [ ] Rule matching: video matches rule's exiftool fields → rule applies
- [ ] Rule matching: video matches no rule + `transcode_only_matched: true` → skipped
- [ ] Rule matching: video matches no rule + `transcode_only_matched: false` → default applies
- [ ] Rule matching: per-destination — same video matches different rules for different destinations
- [ ] Rule matching: first match wins (two rules match same video+dest → first in YAML wins)
- [ ] Filter: color match → LUT applied
- [ ] Filter: ISO >= threshold → denoise applied
- [ ] Filter: color + ISO both match → both LUT and denoise applied
- [ ] Filter: no filter match → default params, no filters
- [ ] Filter: missing metadata field → condition false, no match
- [ ] Mass delete: plan deletes > threshold → requires confirmation flag
- [ ] Dry-run: `moulinette sync --dry-run` prints plan, makes zero filesystem changes
- [ ] Dry-run output shows: file path, matched rule name, applied filters, output path, action (transcode/delete/skip)

---

## Phase 3: Transcode Executor

**ADRs**: 0003 (ExifTool detection), 0006 (atomic writes, deletion safeguards)

**Goal**: Execute the sync plan. Transcode files with ffmpeg, apply LUTs and denoise, preserve metadata/timecode/frame rate, write atomically.

### Tasks

1. ffprobe wrapper — extract frame rate, timecode, duration, resolution from source
2. ffmpeg command builder — construct filter graph from resolved rule (LUT, denoise, scale, codec)
3. Atomic write — transcode to sibling temp file, rename on success
4. Metadata preservation — `-map_metadata 0`, explicit timecode/frame-rate flags
5. Audio handling — copy as-is (`-c:a copy`)
6. Concurrent executor — N parallel transcodes (configurable)
7. Error handling — ffmpeg failure → delete temp file, log error, continue
8. Log profile detection integration — exiftool result feeds rule matching
9. Unknown/failed detection → skip file, preserve existing output

### Acceptance criteria

- [ ] ffprobe extracts correct frame rate (including fractional: 23.976, 29.97)
- [ ] ffprobe extracts timecode when present
- [ ] ffmpeg command includes correct input/output paths
- [ ] ffmpeg command includes LUT filter when rule specifies one
- [ ] ffmpeg command includes denoise filter when ISO threshold met
- [ ] ffmpeg command includes scale filter for 1080p target
- [ ] ffmpeg command preserves timecode (`-timecode` flag)
- [ ] ffmpeg command preserves exact frame rate (`-r` flag with source value)
- [ ] ffmpeg command copies audio (`-c:a copy`)
- [ ] ffmpeg command maps all metadata (`-map_metadata 0`)
- [ ] Transcode writes to sibling temp file (`.moulinette-tmp-<pid>-<name>`)
- [ ] Successful transcode → atomic rename to final path
- [ ] Failed transcode → temp file deleted, error logged, existing output preserved
- [ ] Concurrent: 2 transcodes run in parallel, third waits
- [ ] Unknown log profile → file skipped, error in log, existing output untouched
- [ ] Extraction failure → file skipped, error in log, existing output untouched
- [ ] Deletion: orphaned dest file removed (when under threshold)
- [ ] Deletion: orphaned dest file over threshold → blocked pending confirmation
- [ ] Empty directories in source → created in destination

---

## Phase 4: Web UI

**ADRs**: 0001 (HTMX embedded), 0009 (Docker deployment)

**Goal**: Web interface for status monitoring, manual sync trigger, dry-run, and config editing.

### Tasks

1. HTTP server (`internal/server/`) with configurable bind address/port
2. Embedded HTMX templates (`internal/web/` via `embed.FS`)
3. Status dashboard — destination online/offline, last sync time
4. Sync button — triggers sync, shows progress
5. Dry-run button — shows plan without executing
6. Config editor — textarea with YAML validation on save
7. SSE endpoint — live log stream
8. Recent/failed transcodes display

### Acceptance criteria

- [ ] Server starts on configured bind address and port
- [ ] Dashboard shows all destinations with online/offline status
- [ ] Sync button triggers sync, page updates without full reload (HTMX)
- [ ] Dry-run button shows plan in page, no filesystem changes
- [ ] Config editor loads current YAML, saves on submit
- [ ] Config editor: invalid YAML → error shown inline, file not changed
- [ ] Config editor: valid YAML → file saved, confirmation shown
- [ ] SSE log stream delivers log lines in real-time
- [ ] Recent transcodes list shows last N completed with duration
- [ ] Failed transcodes list shows errors with source path
- [ ] Server binds to `127.0.0.1` when configured (not accessible from LAN)
- [ ] Server binds to `0.0.0.0` when configured (accessible from LAN)

---

## Phase 5: Docker & Deploy

**ADRs**: 0009 (Docker deployment), 0010 (Docker image)

**Goal**: Production-ready Docker image deployed on NAS. Full end-to-end test with real data.

### Tasks

1. Verify Dockerfile builds (multi-stage, ExifTool 13.69+)
2. Verify docker-compose.yml deploys correctly
3. End-to-end test: real source library → real destinations
4. SSHFS mount test: laptop online/offline scenarios
5. Resource limit test: verify Docker cgroup limits constrain ffmpeg
6. Documentation: deployment guide, troubleshooting

### Acceptance criteria

- [ ] `docker build .` succeeds
- [ ] `docker compose up -d` starts container
- [ ] Container has ffmpeg, ffprobe, exiftool 13.69+ available
- [ ] `docker exec moulinette exiftool -ver` returns 13.05+
- [ ] Web UI accessible via SSH tunnel (`ssh -L 8080:127.0.0.1:8080`)
- [ ] Source library mounted read-only inside container
- [ ] Destination libraries writable inside container
- [ ] SSHFS destination: mount on host, verify container sees it
- [ ] SSHFS destination: unmount on host, verify container marks offline
- [ ] SSHFS destination: remount on host, restart container, verify online again
- [ ] Full sync: real GoPro file → transcoded output in Immich dest with LUT
- [ ] Full sync: real GoPro file → transcoded output in Resolve dest without LUT
- [ ] Full sync: output plays in Immich with correct colors and GPS data
- [ ] Full sync: output relinks in Resolve with matching timecode/frame rate
- [ ] Docker resource limits: `docker stats` shows CPU/memory within limits during transcode
- [ ] Container restart: temp files cleaned, no corrupted outputs
