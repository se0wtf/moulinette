# SSHFS mount for laptop destination library

The Resolve proxy destination library lives on the user's laptop. Rather than implementing SSH push in moulinette, the laptop's directory is mounted on the NAS via SSHFS. Moulinette sees it as a local path. When the laptop is offline, the mount is stale — the scan-time accessibility check catches this and skips the destination with a warning.

Considered: app pushes via Go SSH library (rejected — adds reconnection logic, partial transfer handling, key management), SMB/NFS share (rejected — SSHFS is simpler for a single-user setup).
