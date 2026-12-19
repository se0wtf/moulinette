package sync

import (
	"testing"
)

func makeScanResult(files ...FileEntry) *ScanResult {
	return &ScanResult{
		Entries:  files,
		Complete: true,
	}
}

func videoFile(relPath string) FileEntry {
	ext := ""
	for i := len(relPath) - 1; i >= 0; i-- {
		if relPath[i] == '.' {
			ext = relPath[i:]
			break
		}
	}
	return FileEntry{
		RelPath: relPath,
		AbsPath: "/root/" + relPath,
		IsVideo: true,
		Ext:     ext,
	}
}

func TestDiff_NewFiles(t *testing.T) {
	source := makeScanResult(
		videoFile("a.mp4"),
		videoFile("b.mov"),
	)
	dest := makeScanResult() // empty

	result := Diff(source, dest, "mp4")

	if len(result.ToTranscode) != 2 {
		t.Errorf("expected 2 to transcode, got %d", len(result.ToTranscode))
	}
	if len(result.ToDelete) != 0 {
		t.Errorf("expected 0 to delete, got %d", len(result.ToDelete))
	}
}

func TestDiff_AlreadySynced(t *testing.T) {
	source := makeScanResult(videoFile("a.mp4"))
	dest := makeScanResult(videoFile("a.mp4"))

	result := Diff(source, dest, "mp4")

	if len(result.ToTranscode) != 0 {
		t.Errorf("expected 0 to transcode, got %d", len(result.ToTranscode))
	}
	if len(result.AlreadySynced) != 1 {
		t.Errorf("expected 1 already synced, got %d", len(result.AlreadySynced))
	}
}

func TestDiff_OrphanedDest(t *testing.T) {
	source := makeScanResult(videoFile("a.mp4"))
	dest := makeScanResult(
		videoFile("a.mp4"),
		videoFile("orphan.mp4"),
	)

	result := Diff(source, dest, "mp4")

	if len(result.ToDelete) != 1 {
		t.Errorf("expected 1 to delete, got %d", len(result.ToDelete))
	}
	if result.ToDelete[0].RelPath != "orphan.mp4" {
		t.Errorf("expected orphan.mp4, got %s", result.ToDelete[0].RelPath)
	}
}

func TestDiff_ContainerConversion(t *testing.T) {
	// Source is .mov, container is mp4 → expected output is .mp4
	source := makeScanResult(videoFile("clip.mov"))
	dest := makeScanResult(videoFile("clip.mp4"))

	result := Diff(source, dest, "mp4")

	if len(result.ToTranscode) != 0 {
		t.Errorf("expected 0 to transcode (clip.mp4 already exists), got %d", len(result.ToTranscode))
	}
	if len(result.AlreadySynced) != 1 {
		t.Errorf("expected 1 already synced, got %d", len(result.AlreadySynced))
	}
}

func TestDiff_Subdirectories(t *testing.T) {
	source := makeScanResult(
		videoFile("dir1/a.mp4"),
		videoFile("dir2/b.mp4"),
	)
	dest := makeScanResult(
		videoFile("dir1/a.mp4"),
	)

	result := Diff(source, dest, "mp4")

	if len(result.ToTranscode) != 1 {
		t.Errorf("expected 1 to transcode, got %d", len(result.ToTranscode))
	}
	if result.ToTranscode[0].RelPath != "dir2/b.mp4" {
		t.Errorf("expected dir2/b.mp4, got %s", result.ToTranscode[0].RelPath)
	}
}

func TestDetectCollisions_SameBasename(t *testing.T) {
	source := makeScanResult(
		videoFile("clip.mov"),
		videoFile("clip.mp4"),
	)

	collisions := detectCollisions(source)
	if len(collisions) != 1 {
		t.Fatalf("expected 1 collision, got %d", len(collisions))
	}
	if collisions[0].BaseName != "clip" {
		t.Errorf("expected basename 'clip', got %q", collisions[0].BaseName)
	}
	if len(collisions[0].Files) != 2 {
		t.Errorf("expected 2 files in collision, got %d", len(collisions[0].Files))
	}
}

func TestDetectCollisions_DifferentDirs(t *testing.T) {
	// Same basename in different directories is NOT a collision.
	source := makeScanResult(
		videoFile("dir1/clip.mov"),
		videoFile("dir2/clip.mp4"),
	)

	collisions := detectCollisions(source)
	if len(collisions) != 0 {
		t.Errorf("expected 0 collisions for different dirs, got %d", len(collisions))
	}
}

func TestDetectCollisions_SameExtension(t *testing.T) {
	// Same basename AND same extension is not possible on a filesystem,
	// but same basename with same ext in different dirs is fine.
	source := makeScanResult(
		videoFile("clip.mp4"),
		videoFile("other.mp4"),
	)

	collisions := detectCollisions(source)
	if len(collisions) != 0 {
		t.Errorf("expected 0 collisions, got %d", len(collisions))
	}
}

func TestDiff_CollisionSkipped(t *testing.T) {
	source := makeScanResult(
		videoFile("clip.mov"),
		videoFile("clip.mp4"),
		videoFile("normal.mp4"),
	)
	dest := makeScanResult()

	result := Diff(source, dest, "mp4")

	// Colliding files should be excluded from ToTranscode.
	if len(result.ToTranscode) != 1 {
		t.Errorf("expected 1 to transcode (normal.mp4 only), got %d", len(result.ToTranscode))
	}
	if result.ToTranscode[0].RelPath != "normal.mp4" {
		t.Errorf("expected normal.mp4, got %s", result.ToTranscode[0].RelPath)
	}
	if len(result.Collisions) != 1 {
		t.Errorf("expected 1 collision reported, got %d", len(result.Collisions))
	}
}

func TestReplaceExt(t *testing.T) {
	tests := []struct {
		input    string
		newExt   string
		expected string
	}{
		{"clip.mov", ".mp4", "clip.mp4"},
		{"dir/clip.mov", ".mp4", "dir/clip.mp4"},
		{"clip", ".mp4", "clip.mp4"},
		{"dir/sub/clip.mkv", ".mp4", "dir/sub/clip.mp4"},
	}
	for _, tt := range tests {
		got := replaceExt(tt.input, tt.newExt)
		if got != tt.expected {
			t.Errorf("replaceExt(%q, %q) = %q, want %q", tt.input, tt.newExt, got, tt.expected)
		}
	}
}

func TestCollisionWarning(t *testing.T) {
	c := Collision{
		Dir:      "videos",
		BaseName: "clip",
		Files: []FileEntry{
			{RelPath: "videos/clip.mov"},
			{RelPath: "videos/clip.mp4"},
		},
	}
	w := c.Warning()
	if w == "" {
		t.Error("expected non-empty warning")
	}
}
