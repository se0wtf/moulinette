# Moulinette

A video library transcoding pipeline that mirrors a source library of camera footage (GoPro, DJI, iPhone, etc.) to one or more destination libraries, applying per-destination transcode rules (codec, resolution, LUT) while preserving metadata and folder structure.

## Language

**Source Library**:
The read-only library of raw camera footage (GoPro, DJI, iPhone, etc.) that moulinette scans and transcodes from. Identified by a `.moulinette-source` marker file at its root. Must not be modified during sync.
_Avoid_: raw library, input library

**Destination Library**:
A target library where transcoded files are written. Each has a name, path, type (`normal` for local, `sshfs` for SSHFS mounts), and container format. A destination can be offline (path inaccessible, mount stale, or mount identity verification fails), in which case it is skipped during sync.
_Avoid_: output library, target library

**Rule**:
A declarative YAML entry that matches source files by exiftool metadata fields and applies conditional filters (color profile → LUT, ISO threshold → denoise) on top of default transcode params. Rules are evaluated **per-destination**: for each destination, the first rule whose match conditions match the video and whose destinations list includes that destination wins. Match fields are generic exiftool field names (e.g. `Make`, `Model`, `ColorMode`, `ISO`).
_Avoid_: filter, profile, preset

**Match Condition**:
A key-value pair within a rule's `match` list, using an exiftool field name as the key (e.g. `Make: "GoPro"`). Within one list entry, all conditions must match (AND). Between entries, any match wins (OR). Numeric comparison supported with `+`/`-` suffixes (e.g. `ISO: "800+"`).
_Avoid_: criterion, predicate

**Filter**:
A conditional action within a rule, matched on exiftool metadata fields (e.g. `ColorMode: "GPLOG2"` → `apply_lut`, `ISO: "800+"` → `apply_noise_reduction`). Action keys (`apply_lut`, `apply_noise_reduction`) are distinguished from condition keys by a known list in code. Multiple matching filters within a rule all apply.
_Avoid_: condition, trigger

**Default**:
The fallback configuration block applied when no rule matches a video for a given destination (only when `transcode_only_matched: false`), and the base that all rules inherit unset fields from. Defines transcode params, metadata preservation flags (`keep_framerate`, `keep_aspect_ratio`, `keep_timecode`), container format, and default destinations.
_Avoid_: fallback, base config

**Sync**:
A single manual pass (triggered by web UI button or CLI) that scans the source library and each online destination library, computes the path/filename diff, and applies the differences (transcode missing files, delete orphaned files). No filesystem watcher. A `dry-run` sync shows the plan without executing.
_Avoid_: run, job, task, watch

**Log Profile**:
The color encoding of the source footage (e.g. GP-Log, GPLOG2, D-Log M, Apple Log, Rec.709, Flat). Determines whether a LUT should be applied. Detected via ExifTool 13.05+ subprocess. Returns one of three states: known, unknown, or extraction-failure. Unknown or failure blocks transcoding for that file.
_Avoid_: color profile, gamma curve

**LUT**:
A color lookup table file (`.cube` format) applied during transcode to convert from a log profile to a display-referred color space (e.g. Rec.709). Specified per filter action via `apply_lut`; absent means no LUT.
_Avoid_: filter, preset

**Mirror**:
The property that destination libraries replicate the exact folder tree of the source library. Empty directories are created; non-video files and symlinks are skipped. Deletions propagate from source to destinations, subject to safeguards (ADR 0006).
_Avoid_: copy, clone, replica
