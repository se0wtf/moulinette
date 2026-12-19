package sync

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DiffResult is the output of comparing source and destination scans.
type DiffResult struct {
	// ToTranscode lists source files that need transcoding (present in
	// source, absent from destination).
	ToTranscode []FileEntry
	// ToDelete lists destination files that are orphaned (present in
	// destination, absent from source).
	ToDelete []FileEntry
	// Collisions lists source files skipped due to basename conflicts.
	Collisions []Collision
	// AlreadySynced lists files present in both (no action needed).
	AlreadySynced []FileEntry
}

// Collision describes a basename conflict in the source library.
type Collision struct {
	// Dir is the directory containing the conflicting files (relative to source root).
	Dir string
	// BaseName is the shared basename without extension.
	BaseName string
	// Files are the conflicting file entries.
	Files []FileEntry
}

// Diff computes the difference between a source scan and a destination scan.
//
// The destination's expected output paths are derived from source files:
//   output_rel = source_rel_with_container_extension
//
// Basename collisions (same name, different extensions in the same directory)
// are detected and both files are excluded from the diff (ADR 0006).
func Diff(source *ScanResult, dest *ScanResult, container string) *DiffResult {
	result := &DiffResult{}

	// Detect basename collisions in the source.
	collisions := detectCollisions(source)
	result.Collisions = collisions

	// Build a set of colliding source relative paths for quick lookup.
	colliding := make(map[string]bool)
	for _, c := range collisions {
		for _, f := range c.Files {
			colliding[f.RelPath] = true
		}
	}

	// Build a set of destination relative paths (video files only).
	destPaths := make(map[string]bool)
	for _, e := range dest.VideoFiles() {
		destPaths[e.RelPath] = true
	}

	// Build expected output paths from source files.
	// output_rel = source_rel with extension replaced by container extension.
	containerExt := "." + strings.TrimPrefix(container, ".")

	// Track which destination paths are expected (for orphan detection).
	expectedDest := make(map[string]bool)

	for _, srcFile := range source.VideoFiles() {
		// Skip colliding files.
		if colliding[srcFile.RelPath] {
			continue
		}

		// Compute expected output path.
		outRel := replaceExt(srcFile.RelPath, containerExt)
		expectedDest[outRel] = true

		if destPaths[outRel] {
			result.AlreadySynced = append(result.AlreadySynced, srcFile)
		} else {
			result.ToTranscode = append(result.ToTranscode, srcFile)
		}
	}

	// Find orphaned destination files (present in dest, not expected from source).
	for _, destFile := range dest.VideoFiles() {
		if !expectedDest[destFile.RelPath] {
			result.ToDelete = append(result.ToDelete, destFile)
		}
	}

	return result
}

// detectCollisions finds source files that share the same basename (without
// extension) in the same directory but have different extensions.
func detectCollisions(source *ScanResult) []Collision {
	// Group video files by directory + basename.
	type key struct {
		dir  string
		base string
	}
	groups := make(map[key][]FileEntry)

	for _, f := range source.VideoFiles() {
		dir := filepath.Dir(f.RelPath)
		ext := filepath.Ext(f.RelPath)
		base := strings.TrimSuffix(filepath.Base(f.RelPath), ext)
		k := key{dir: dir, base: base}
		groups[k] = append(groups[k], f)
	}

	var collisions []Collision
	for k, files := range groups {
		if len(files) < 2 {
			continue
		}
		// Check if extensions differ.
		exts := make(map[string]bool)
		for _, f := range files {
			exts[f.Ext] = true
		}
		if len(exts) > 1 {
			collisions = append(collisions, Collision{
				Dir:      k.dir,
				BaseName: k.base,
				Files:    files,
			})
		}
	}

	return collisions
}

// replaceExt replaces the file extension in a relative path.
func replaceExt(relPath, newExt string) string {
	ext := filepath.Ext(relPath)
	return strings.TrimSuffix(relPath, ext) + newExt
}

// CollisionWarning formats a collision as a human-readable warning string.
func (c Collision) Warning() string {
	var names []string
	for _, f := range c.Files {
		names = append(names, filepath.Base(f.RelPath))
	}
	return fmt.Sprintf("basename collision in %s: %s share basename %q — skipping all",
		c.Dir, strings.Join(names, ", "), c.BaseName)
}
