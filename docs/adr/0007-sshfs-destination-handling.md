# SSHFS destination handling with mount identity verification

SSHFS operations can block indefinitely after connection loss. A stale mount can hang the entire sync. Additionally, a simple write-test is insufficient: if SSHFS is unmounted, writing to the underlying directory succeeds silently, filling the NAS filesystem while reporting success.

## Mount identity verification

Before any scan or write to a destination, verify the mount identity:

- **For `type: sshfs`**: check `/proc/self/mountinfo` inside the container. The destination path must appear as a `fuse.sshfs` mount. If it's a plain directory (not a mount point), mark the destination offline. This catches the "unmounted SSHFS, underlying dir writable" case.
- **For `type: normal`**: verify the path exists and is a directory. Optionally verify a `.moulinette-dest` marker file exists (written on first successful sync).

## Timeouts and isolation

- **Scan timeout**: destination scans have a configurable timeout (default 30s, `scan_timeout_seconds` in YAML). Timeout marks destination offline.
- **Write timeout**: ffmpeg writes to SSHFS are time-bounded (configurable, `write_timeout_seconds`, default 300s). On timeout, kill ffmpeg and mark destination offline.
- **Transcode isolation**: each destination's transcodes run in a separate goroutine. A hung SSHFS destination never blocks other destinations. Note: goroutine timeouts alone cannot cancel blocked filesystem I/O — the mount identity check is the primary defense, timeouts are secondary.

## Docker considerations

Docker bind mounts use private propagation by default. If the host remounts SSHFS, the change may not propagate to a running container. Document a container restart as the recovery procedure after host-side mount changes.

SSHFS restricts file access to the mounting user by default. Ensure the Docker container's runtime user matches the SSHFS mounting user, or use `allow_other` in the SSHFS mount options.
