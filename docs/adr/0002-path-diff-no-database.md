# Path/filename diff, manual sync, no state database

Sync works by scanning the source library and each destination library, computing differences based solely on file paths and filenames. Files in source but not in dest are transcoded; files in dest but not in source are deleted (subject to safeguards in ADR 0006). No SQLite, no content hashing, no state tracking.

Sync is **manual only** — triggered by the web UI sync button or CLI command. No filesystem watcher (fsnotify removed). The user copies footage to the NAS when ready, then clicks sync. This eliminates watcher complexity, event coalescing, debouncing, and file-stability concerns.

Rule changes are not auto-detected — if you edit transcode rules, you manually delete affected destination files and re-sync.

Considered: content-hash tracking with SQLite (rejected — config-only state), fsnotify watcher (rejected — manual sync is sufficient for the user's workflow).
