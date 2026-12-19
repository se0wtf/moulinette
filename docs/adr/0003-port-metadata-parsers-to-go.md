# ExifTool subprocess for log profile detection

Log profile detection (GP-Log, D-Log, Apple Log) determines whether a LUT is applied during transcode. GoPro embeds log profile in GPMF binary stream (`gpmd`); DJI in protobuf-based `djmd` stream or QuickTime keys.

We use ExifTool as a subprocess to extract log profile metadata. **ExifTool 13.05+ is required** — DJI `djmd` protobuf decoding was introduced in 13.05. The Dockerfile downloads the latest ExifTool from exiftool.org (not the Debian package, which ships 12.57 in Bookworm).

The detector returns three distinct states: **known profile**, **unknown profile**, **extraction failure**. Unknown profile or extraction failure blocks transcoding for that file — the error is logged and the video is skipped. It never silently falls back to Rec.709. The file will be retried on every subsequent sync until the rule or detection code is fixed.

Considered: porting GPMF/djmd parsers to Go (rejected — ExifTool already solves the problem), cgo with official C parser (rejected — unnecessary complexity), Debian-packaged ExifTool (rejected — version 12.57 lacks DJI protobuf support).
