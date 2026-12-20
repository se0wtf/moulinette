package sync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/se0wtf/moulinette/internal/config"
)

func TestScanner_BasicWalk(t *testing.T) {
	root := t.TempDir()

	// Create test files.
	os.MkdirAll(filepath.Join(root, "subdir"), 0o755)
	os.WriteFile(filepath.Join(root, "video1.mp4"), []byte("fake"), 0o644)
	os.WriteFile(filepath.Join(root, "video2.mov"), []byte("fake"), 0o644)
	os.WriteFile(filepath.Join(root, "subdir", "video3.mp4"), []byte("fake"), 0o644)
	os.WriteFile(filepath.Join(root, "readme.txt"), []byte("not video"), 0o644)

	s := NewScanner()
	result, err := s.Scan(root)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}

	if !result.Complete {
		t.Error("expected complete scan")
	}

	videos := result.VideoFiles()
	if len(videos) != 3 {
		t.Errorf("expected 3 video files, got %d", len(videos))
	}

	dirs := result.Directories()
	if len(dirs) != 1 {
		t.Errorf("expected 1 directory, got %d", len(dirs))
	}
}

func TestScanner_SkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	realDir := t.TempDir()

	os.WriteFile(filepath.Join(realDir, "video.mp4"), []byte("fake"), 0o644)
	if err := os.Symlink(realDir, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	s := NewScanner()
	result, err := s.Scan(root)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}

	// Symlinked directory should not be traversed.
	for _, e := range result.Entries {
		if e.RelPath == "link/video.mp4" {
			t.Error("symlinked directory should not be traversed")
		}
	}
}

func TestScanner_NonExistentRoot(t *testing.T) {
	s := NewScanner()
	_, err := s.Scan("/nonexistent/path")
	if err == nil {
		t.Error("expected error for non-existent root")
	}
}

func TestScanner_HandlesSpecialChars(t *testing.T) {
	root := t.TempDir()

	// Directory with spaces, accents, brackets.
	specialDir := filepath.Join(root, "Nouvelle-Calédonie [2015-XX]")
	os.MkdirAll(specialDir, 0o755)
	os.WriteFile(filepath.Join(specialDir, "vidéo été.mp4"), []byte("fake"), 0o644)

	s := NewScanner()
	result, err := s.Scan(root)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}

	videos := result.VideoFiles()
	if len(videos) != 1 {
		t.Fatalf("expected 1 video, got %d", len(videos))
	}
	if videos[0].RelPath != "Nouvelle-Calédonie [2015-XX]/vidéo été.mp4" {
		t.Errorf("unexpected rel path: %s", videos[0].RelPath)
	}
}

func TestMountChecker_NormalDestination(t *testing.T) {
	root := t.TempDir()

	mc := NewMountChecker()
	dest := config.Destination{Name: "test", Path: root, Type: "normal", Container: "mp4"}
	status := mc.CheckDestination(dest, root)

	if !status.Online {
		t.Errorf("expected online, got offline: %s", status.Reason)
	}
}

func TestMountChecker_MissingPath(t *testing.T) {
	mc := NewMountChecker()
	// /nonexistent cannot be created (permission denied on /), so it should be offline.
	dest := config.Destination{Name: "test", Path: "/nonexistent", Type: "normal", Container: "mp4"}
	status := mc.CheckDestination(dest, "/nonexistent")

	if status.Online {
		t.Error("expected offline for uncreatable path")
	}
}

func TestMountChecker_AutoCreateSubdir(t *testing.T) {
	root := t.TempDir()
	mc := NewMountChecker()

	// Subdirectory that doesn't exist yet under a writable parent.
	subdir := filepath.Join(root, "new-dest", "nested")
	dest := config.Destination{Name: "test", Path: subdir, Type: "normal", Container: "mp4"}
	status := mc.CheckDestination(dest, subdir)

	if !status.Online {
		t.Errorf("expected online for auto-created subdir, got offline: %s", status.Reason)
	}

	// Verify the directory was actually created.
	if info, err := os.Stat(subdir); err != nil || !info.IsDir() {
		t.Error("expected subdirectory to be created")
	}
}

func TestMountChecker_SSHFSSubdirNotYetCreated(t *testing.T) {
	root := t.TempDir()

	// Fake mountinfo: root is a fuse.sshfs mount, but the subdir doesn't exist yet.
	mountInfo := filepath.Join(root, "mountinfo")
	content := "36 25 0:32 / / rw,relatime - rootfs rootfs rw\n" +
		"42 36 0:46 / " + root + " rw,relatime - fuse.sshfs user@host rw\n"
	os.WriteFile(mountInfo, []byte(content), 0o644)

	mc := &MountChecker{MountInfoPath: mountInfo}

	// Destination is a subdir of the sshfs mount that doesn't exist yet.
	subdir := filepath.Join(root, "library", "videos")
	dest := config.Destination{Name: "test", Path: subdir, Type: "sshfs", Container: "mp4"}
	status := mc.CheckDestination(dest, subdir)

	if !status.Online {
		t.Errorf("expected online for sshfs subdir under valid mount, got offline: %s", status.Reason)
	}

	// Verify the subdirectory was created.
	if info, err := os.Stat(subdir); err != nil || !info.IsDir() {
		t.Error("expected subdirectory to be created under sshfs mount")
	}
}

func TestMountChecker_SSHFSNotMounted(t *testing.T) {
	root := t.TempDir()

	// Create a fake mountinfo that doesn't include our path.
	mountInfo := filepath.Join(root, "mountinfo")
	os.WriteFile(mountInfo, []byte("36 25 0:32 / / rw,relatime - rootfs rootfs rw\n"), 0o644)

	mc := &MountChecker{MountInfoPath: mountInfo}
	dest := config.Destination{Name: "test", Path: root, Type: "sshfs", Container: "mp4"}
	status := mc.CheckDestination(dest, root)

	if status.Online {
		t.Error("expected offline for sshfs not in mountinfo")
	}
}

func TestMountChecker_SSHFSMounted(t *testing.T) {
	root := t.TempDir()

	// Create a fake mountinfo that includes our path as fuse.sshfs.
	mountInfo := filepath.Join(root, "mountinfo")
	content := "36 25 0:32 / / rw,relatime - rootfs rootfs rw\n" +
		"42 36 0:46 / " + root + " rw,relatime - fuse.sshfs user@host rw\n"
	os.WriteFile(mountInfo, []byte(content), 0o644)

	mc := &MountChecker{MountInfoPath: mountInfo}
	dest := config.Destination{Name: "test", Path: root, Type: "sshfs", Container: "mp4"}
	status := mc.CheckDestination(dest, root)

	if !status.Online {
		t.Errorf("expected online for mounted sshfs, got: %s", status.Reason)
	}
}

func TestMountChecker_SSHFSWrongFSType(t *testing.T) {
	root := t.TempDir()

	mountInfo := filepath.Join(root, "mountinfo")
	content := "42 36 0:46 / " + root + " rw,relatime - nfs server:/path rw\n"
	os.WriteFile(mountInfo, []byte(content), 0o644)

	mc := &MountChecker{MountInfoPath: mountInfo}
	dest := config.Destination{Name: "test", Path: root, Type: "sshfs", Container: "mp4"}
	status := mc.CheckDestination(dest, root)

	if status.Online {
		t.Error("expected offline for wrong fs type")
	}
}

func TestUnescapeMountInfo(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"/path/to/dir", "/path/to/dir"},
		{"/path\\040with\\040spaces", "/path with spaces"},
		{"/path\\134backslash", "/path\\backslash"},
	}
	for _, tt := range tests {
		got := unescapeMountInfo(tt.input)
		if got != tt.expected {
			t.Errorf("unescapeMountInfo(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}
