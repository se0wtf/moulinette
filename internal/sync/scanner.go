package sync

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Scanner walks a library directory tree and collects file entries.
type Scanner struct {
	// FollowSymlinks controls whether symlinked directories are traversed.
	// Default false — symlinks are skipped (ADR: mirror skips symlinks).
	FollowSymlinks bool
}

// NewScanner returns a Scanner with default settings.
func NewScanner() *Scanner {
	return &Scanner{FollowSymlinks: false}
}

// Scan walks the directory tree at root and returns all entries.
// Non-fatal errors (unreadable subdirectories) are collected in
// ScanResult.Errors and set Complete=false.
func (s *Scanner) Scan(root string) (*ScanResult, error) {
	root = filepath.Clean(root)

	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("scan root %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("scan root %s: not a directory", root)
	}

	result := &ScanResult{
		Root:     root,
		Complete: true,
	}

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Non-fatal: record and continue (ADR 0006 — incomplete scan
			// suppresses deletion but doesn't abort the sync).
			result.Errors = append(result.Errors, fmt.Errorf("%s: %w", path, err))
			result.Complete = false
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("rel %s: %w", path, err))
			result.Complete = false
			return nil
		}

		// Skip the root itself.
		if rel == "." {
			return nil
		}

		// Skip symlinks (ADR: mirror skips symlinks).
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		entry := FileEntry{
			AbsPath: path,
			RelPath: rel,
			IsDir:   d.IsDir(),
		}

		if !d.IsDir() {
			ext := strings.ToLower(filepath.Ext(path))
			entry.Ext = ext
			entry.IsVideo = VideoExtensions[ext]
		}

		result.Entries = append(result.Entries, entry)
		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", root, err)
	}

	return result, nil
}
