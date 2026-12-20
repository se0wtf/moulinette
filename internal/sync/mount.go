package sync

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/se0wtf/moulinette/internal/config"
)

// MountChecker verifies destination availability before scanning.
// For sshfs destinations, it checks /proc/self/mountinfo to confirm
// the path is actually a fuse.sshfs mount — not just a writable
// directory on the underlying filesystem (ADR 0007).
type MountChecker struct {
	// MountInfoPath is the path to the mount info file.
	// Defaults to /proc/self/mountinfo. Overridable for testing.
	MountInfoPath string
}

// NewMountChecker returns a MountChecker with default settings.
func NewMountChecker() *MountChecker {
	return &MountChecker{MountInfoPath: "/proc/self/mountinfo"}
}

// CheckDestination verifies a destination is available for sync.
// Returns a DestStatus with Online=true or Online=false + Reason.
//
// For "normal" type destinations, missing directories are auto-created.
// For "sshfs" type, we find the nearest existing ancestor path and verify
// it's a fuse.sshfs mount — the full destination path may be a not-yet-created
// subdirectory of the mount.
func (m *MountChecker) CheckDestination(dest config.Destination, resolvedPath string) DestStatus {
	status := DestStatus{Name: dest.Name}

	// Find the nearest existing ancestor for mount verification.
	existingPath, err := findNearestExisting(resolvedPath)
	if err != nil {
		status.Online = false
		status.Reason = fmt.Sprintf("path not accessible: %v", err)
		return status
	}

	// sshfs: verify the nearest existing ancestor is a fuse.sshfs mount.
	if dest.Type == "sshfs" {
		mounted, fsType, err := m.findMount(existingPath)
		if err != nil {
			status.Online = false
			status.Reason = fmt.Sprintf("mount check failed: %v", err)
			return status
		}
		if !mounted {
			status.Online = false
			status.Reason = "not a mount point (sshfs not mounted — writing here would fill the host filesystem)"
			return status
		}
		if fsType != "fuse.sshfs" && fsType != "sshfs" {
			status.Online = false
			status.Reason = fmt.Sprintf("mounted as %q, expected fuse.sshfs", fsType)
			return status
		}
	}

	// Auto-create the full destination path if it doesn't exist yet.
	if existingPath != resolvedPath {
		if err := os.MkdirAll(resolvedPath, 0o755); err != nil {
			status.Online = false
			status.Reason = fmt.Sprintf("cannot create directory: %v", err)
			return status
		}
	}

	status.Online = true
	return status
}

// findNearestExisting walks up the directory tree until it finds an
// existing path. Returns the nearest existing ancestor path.
func findNearestExisting(path string) (string, error) {
	cleaned := filepath.Clean(path)
	for {
		info, err := os.Stat(cleaned)
		if err == nil {
			if !info.IsDir() {
				return "", fmt.Errorf("%s exists but is not a directory", cleaned)
			}
			return cleaned, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cleaned)
		if parent == cleaned {
			return "", fmt.Errorf("no existing ancestor found for %s", path)
		}
		cleaned = parent
	}
}

// findMount looks up a path in the mount info file.
// Returns (mounted, fsType, error).
func (m *MountChecker) findMount(path string) (bool, string, error) {
	f, err := os.Open(m.MountInfoPath)
	if err != nil {
		return false, "", fmt.Errorf("open %s: %w", m.MountInfoPath, err)
	}
	defer f.Close()

	// Normalize the target path for comparison.
	target := strings.TrimRight(path, "/")

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}

		// /proc/self/mountinfo format:
		// id parent major:minor root mountpoint options optional... - fstype source superopts
		// Field 4 (index 4) is the mount point.
		// The separator " - " divides optional fields from fstype/source/superopts.
		mountPoint := fields[4]

		// Unescape octal sequences in mount point (e.g. \040 for space).
		mountPoint = unescapeMountInfo(mountPoint)

		if mountPoint == target {
			// Find the " - " separator to locate the fstype field.
			sepIdx := -1
			for i, f := range fields {
				if f == "-" {
					sepIdx = i
					break
				}
			}
			if sepIdx >= 0 && sepIdx+1 < len(fields) {
				return true, fields[sepIdx+1], nil
			}
			return true, "unknown", nil
		}
	}

	if err := scanner.Err(); err != nil {
		return false, "", fmt.Errorf("read %s: %w", m.MountInfoPath, err)
	}

	return false, "", nil
}

// unescapeMountInfo decodes octal escape sequences used in mountinfo
// (e.g. \040 = space, \011 = tab, \012 = newline, \134 = backslash).
func unescapeMountInfo(s string) string {
	var result strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			// Check for octal escape: \XYZ where X, Y, Z are octal digits.
			octal := s[i+1 : i+4]
			var val int
			ok := true
			for _, c := range octal {
				if c < '0' || c > '7' {
					ok = false
					break
				}
				val = val*8 + int(c-'0')
			}
			if ok {
				result.WriteByte(byte(val))
				i += 3
				continue
			}
		}
		result.WriteByte(s[i])
	}
	return result.String()
}
