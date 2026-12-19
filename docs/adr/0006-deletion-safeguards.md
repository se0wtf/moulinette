# Deletion safeguards for path-based reconciliation

Path-only diff with deletion propagation can cause accidental mass deletion (e.g. source volume unmounts, empty mountpoint scans as empty, all destination files deleted). The following safeguards are mandatory:

- **Library identity marker**: a `.moulinette-source` file at the source root. If missing during scan, abort sync entirely.
- **Reject overlapping roots**: validate at startup that no source/destination paths overlap, including destination-to-destination overlaps.
- **Suppress deletion on incomplete scan**: if any subdirectory fails to read, skip the deletion phase.
- **Mass deletion threshold**: if a sync would delete more than N files (configurable, default 10), require explicit confirmation via web UI.
- **Atomic writes**: transcode to a temp file **in the same directory as the final output** (sibling temp file, not a separate /data volume — avoids EXDEV cross-device rename failures), then atomic rename on success.
- **Basename collision handling**: if two source files in the same directory share the same basename but different extensions (e.g. `clip.mov` and `clip.mp4`), log an error and skip both files. The user is expected to resolve naming conflicts in the source library. No dynamic output path mapping — output filename is always `basename + container_extension`.
- **Failed transcodes never trigger deletion**: if a source file fails transcoding (metadata error, ffmpeg error), its existing destination output (if any) is preserved. Skipped files are not treated as orphaned.
