// Package sync implements the sync engine: scanning, diffing, rule matching,
// and plan generation. The plan is a pure function of the config and
// filesystem state — no side effects. Execution (Phase 3) consumes the plan.
//
// Design decisions realized here:
//   ADR 0002 — path/filename diff, manual sync, no database
//   ADR 0006 — deletion safeguards, collision skip, incomplete scan suppression
//   ADR 0007 — mount identity verification, destination isolation
//   ADR 0008 — per-destination first-match rule engine, generic exiftool fields
package sync



// VideoExtensions are the file extensions recognized as video files.
var VideoExtensions = map[string]bool{
	".mp4":  true,
	".mov":  true,
	".mkv":  true,
	".avi":  true,
	".mts":  true,
	".m2ts": true,
	".ts":   true,
	".lrv":  true,
}

// SourceMarkerFile is the marker file that must exist at the source root.
// Its absence means the source library is not mounted (ADR 0006).
const SourceMarkerFile = ".moulinette-source"

// FileEntry is a single file or directory found during a scan.
type FileEntry struct {
	// AbsPath is the absolute path on disk.
	AbsPath string
	// RelPath is the path relative to the library root.
	RelPath string
	// IsDir is true for directories, false for files.
	IsDir bool
	// IsVideo is true for files with a recognized video extension.
	IsVideo bool
	// Ext is the lowercase file extension (e.g. ".mp4"), empty for directories.
	Ext string
}

// ScanResult is the output of scanning one library.
type ScanResult struct {
	// Root is the absolute path that was scanned.
	Root string
	// Entries contains all files and directories found.
	Entries []FileEntry
	// Errors contains non-fatal errors encountered during the walk.
	// When non-empty, the scan is considered incomplete and deletion
	// must be suppressed (ADR 0006).
	Errors []error
	// Complete is true when the walk finished without errors.
	Complete bool
}

// VideoFiles returns only the video file entries from the scan.
func (s *ScanResult) VideoFiles() []FileEntry {
	var out []FileEntry
	for _, e := range s.Entries {
		if e.IsVideo {
			out = append(out, e)
		}
	}
	return out
}

// Directories returns only the directory entries from the scan.
func (s *ScanResult) Directories() []FileEntry {
	var out []FileEntry
	for _, e := range s.Entries {
		if e.IsDir {
			out = append(out, e)
		}
	}
	return out
}

// DestStatus is the availability state of a destination library.
type DestStatus struct {
	Name   string
	Online bool
	Reason string // populated when Offline
}

// Action is what the plan decides to do with a file for a destination.
type Action int

const (
	// ActionTranscode means the file should be transcoded to this destination.
	ActionTranscode Action = iota
	// ActionDelete means the destination file is orphaned and should be deleted.
	ActionDelete
	// ActionSkip means no action (already synced, or intentionally skipped).
	ActionSkip
	// ActionError means the file could not be processed (collision, metadata failure).
	ActionError
)

func (a Action) String() string {
	switch a {
	case ActionTranscode:
		return "transcode"
	case ActionDelete:
		return "delete"
	case ActionSkip:
		return "skip"
	case ActionError:
		return "error"
	default:
		return "unknown"
	}
}

// ResolvedParams is the final transcode configuration for a file+destination
// pair, after merging default and rule overrides.
type ResolvedParams struct {
	KeepFramerate   bool
	KeepAspectRatio bool
	KeepTimecode    bool
	Container       string
	Codec           string
	Resolution      string
	CRF             int
	Audio           string
	ApplyLUT        string // resolved absolute path, empty if no LUT
	ApplyDenoise    bool
}

// FilePlan is the plan for one source file across one destination.
type FilePlan struct {
	// SourceRel is the source file's path relative to the source root.
	SourceRel string
	// SourceAbs is the absolute path to the source file.
	SourceAbs string
	// DestName is the destination this plan entry applies to.
	DestName string
	// Action is what to do.
	Action Action
	// RuleName is the name of the matched rule, or "" if default/no match.
	RuleName string
	// OutputRel is the expected output path relative to the destination root.
	// Only set for ActionTranscode.
	OutputRel string
	// Params is the resolved transcode configuration.
	// Only set for ActionTranscode.
	Params ResolvedParams
	// Reason explains skip/error decisions.
	Reason string
}

// DeletePlan is the plan for deleting an orphaned destination file.
type DeletePlan struct {
	DestName string
	RelPath  string
	AbsPath  string
}

// SyncPlan is the complete plan for a sync pass.
type SyncPlan struct {
	// FilePlans contains per-file, per-destination decisions.
	FilePlans []FilePlan
	// Deletes contains orphaned destination files to remove.
	Deletes []DeletePlan
	// DestStatuses records online/offline state for each destination.
	DestStatuses []DestStatus
	// Warnings contains non-fatal issues (collisions, offline dests, etc.).
	Warnings []string
	// SourceComplete is false when the source scan had errors.
	// When false, deletion is suppressed (ADR 0006).
	SourceComplete bool
	// MassDeleteRequired is true when deletes exceed the configured threshold.
	MassDeleteRequired bool
	// DeleteCount is the total number of planned deletions.
	DeleteCount int
}

// TranscodeCount returns the number of planned transcodes.
func (p *SyncPlan) TranscodeCount() int {
	n := 0
	for _, fp := range p.FilePlans {
		if fp.Action == ActionTranscode {
			n++
		}
	}
	return n
}

// ErrorCount returns the number of files with errors.
func (p *SyncPlan) ErrorCount() int {
	n := 0
	for _, fp := range p.FilePlans {
		if fp.Action == ActionError {
			n++
		}
	}
	return n
}


