package sync

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/se0wtf/moulinette/internal/config"
	"github.com/se0wtf/moulinette/internal/metadata"
)

// Planner generates a SyncPlan from the config and filesystem state.
// The plan is a pure function — no side effects. Execution is Phase 3.
type Planner struct {
	cfg       *config.Config
	scanner   *Scanner
	mounts    *MountChecker
	matcher   *Matcher
	exiftool  *metadata.ExifTool
}

// NewPlanner creates a Planner with the given dependencies.
func NewPlanner(cfg *config.Config, exiftool *metadata.ExifTool) *Planner {
	return &Planner{
		cfg:      cfg,
		scanner:  NewScanner(),
		mounts:   NewMountChecker(),
		matcher:  NewMatcher(cfg),
		exiftool: exiftool,
	}
}

// SetMountInfoPath overrides the mount info path (for testing).
func (p *Planner) SetMountInfoPath(path string) {
	p.mounts.MountInfoPath = path
}

// BuildPlan generates the complete sync plan without executing anything.
func (p *Planner) BuildPlan() (*SyncPlan, error) {
	plan := &SyncPlan{
		SourceComplete: true,
	}

	sourcePath := p.cfg.ResolvePath(p.cfg.Source.Path)

	// 1. Verify source directory exists and ensure marker file (ADR 0006).
	// If the source directory exists but the marker is missing, create it.
	// If the directory itself doesn't exist, the source is not mounted.
	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("source path %s not accessible — is the source library mounted? (%v)", sourcePath, err)
	}
	if !sourceInfo.IsDir() {
		return nil, fmt.Errorf("source path %s is not a directory", sourcePath)
	}

	markerPath := filepath.Join(sourcePath, SourceMarkerFile)
	if _, err := os.Stat(markerPath); err != nil {
		// Marker missing but directory exists — auto-create it.
		if err := os.WriteFile(markerPath, []byte("moulinette source marker\n"), 0o644); err != nil {
			return nil, fmt.Errorf("source marker %s missing and cannot be created: %v", markerPath, err)
		}
	}

	// 2. Scan source library.
	sourceScan, err := p.scanner.Scan(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("scan source: %w", err)
	}
	plan.SourceComplete = sourceScan.Complete
	if !sourceScan.Complete {
		for _, e := range sourceScan.Errors {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("source scan incomplete: %v", e))
		}
	}

	// 3. Check each destination and scan online ones.
	type destScan struct {
		dest   config.Destination
		status DestStatus
		scan   *ScanResult
	}
	var destScans []destScan

	for _, dest := range p.cfg.Destinations {
		resolvedPath := p.cfg.ResolvePath(dest.Path)
		status := p.mounts.CheckDestination(dest, resolvedPath)
		plan.DestStatuses = append(plan.DestStatuses, status)

		if !status.Online {
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("destination %q offline: %s", dest.Name, status.Reason))
			destScans = append(destScans, destScan{dest: dest, status: status})
			continue
		}

		scan, err := p.scanner.Scan(resolvedPath)
		if err != nil {
			plan.Warnings = append(plan.Warnings,
				fmt.Sprintf("destination %q scan failed: %v", dest.Name, err))
			status.Online = false
			status.Reason = fmt.Sprintf("scan failed: %v", err)
			destScans = append(destScans, destScan{dest: dest, status: status})
			continue
		}

		destScans = append(destScans, destScan{dest: dest, status: status, scan: scan})
	}

	// 4. Detect collisions in source (once, shared across destinations).
	collisions := detectCollisions(sourceScan)
	collidingPaths := make(map[string]bool)
	for _, c := range collisions {
		plan.Warnings = append(plan.Warnings, c.Warning())
		for _, f := range c.Files {
			collidingPaths[f.RelPath] = true
		}
	}

	// 5. For each online destination, compute the diff and match rules.
	for _, ds := range destScans {
		if !ds.status.Online {
			continue
		}

		diff := Diff(sourceScan, ds.scan, ds.dest.Container)

		// 5a. Plan transcodes.
		for _, srcFile := range diff.ToTranscode {
			if collidingPaths[srcFile.RelPath] {
				plan.FilePlans = append(plan.FilePlans, FilePlan{
					SourceRel: srcFile.RelPath,
					SourceAbs: srcFile.AbsPath,
					DestName:  ds.dest.Name,
					Action:    ActionError,
					Reason:    "basename collision",
				})
				continue
			}

			fp := p.planTranscode(srcFile, ds.dest)
			plan.FilePlans = append(plan.FilePlans, fp)
		}

		// 5b. Plan collision errors for already-synced colliding files.
		for _, srcFile := range diff.AlreadySynced {
			if collidingPaths[srcFile.RelPath] {
				plan.FilePlans = append(plan.FilePlans, FilePlan{
					SourceRel: srcFile.RelPath,
					SourceAbs: srcFile.AbsPath,
					DestName:  ds.dest.Name,
					Action:    ActionError,
					Reason:    "basename collision",
				})
			}
		}

		// 5c. Plan deletions (suppressed if source scan incomplete — ADR 0006).
		if plan.SourceComplete {
			for _, delFile := range diff.ToDelete {
				plan.Deletes = append(plan.Deletes, DeletePlan{
					DestName: ds.dest.Name,
					RelPath:  delFile.RelPath,
					AbsPath:  delFile.AbsPath,
				})
			}
		} else {
			if len(diff.ToDelete) > 0 {
				plan.Warnings = append(plan.Warnings,
					fmt.Sprintf("destination %q: %d orphaned files NOT deleted (source scan incomplete)",
						ds.dest.Name, len(diff.ToDelete)))
			}
		}
	}

	// 6. Check mass delete threshold.
	plan.DeleteCount = len(plan.Deletes)
	threshold := p.cfg.Settings.MassDeleteThreshold
	if threshold <= 0 {
		threshold = 10 // default
	}
	if plan.DeleteCount > threshold {
		plan.MassDeleteRequired = true
		plan.Warnings = append(plan.Warnings,
			fmt.Sprintf("mass delete: %d files exceed threshold of %d — confirmation required",
				plan.DeleteCount, threshold))
	}

	return plan, nil
}

// planTranscode creates a FilePlan for one source file + destination.
func (p *Planner) planTranscode(srcFile FileEntry, dest config.Destination) FilePlan {
	fp := FilePlan{
		SourceRel: srcFile.RelPath,
		SourceAbs: srcFile.AbsPath,
		DestName:  dest.Name,
	}

	// Extract metadata for rule matching.
	// Collect all fields referenced in rules + filters.
	fields := p.collectFields()
	meta, err := p.exiftool.Extract(srcFile.AbsPath, fields)
	if err != nil {
		fp.Action = ActionError
		fp.Reason = fmt.Sprintf("metadata extraction failed: %v", err)
		return fp
	}

	// Match rules.
	result := p.matcher.Match(meta, dest.Name)

	// Check if we should transcode.
	shouldTranscode, skipReason := p.matcher.ShouldTranscode(result, dest.Name)
	if !shouldTranscode {
		fp.Action = ActionSkip
		fp.Reason = skipReason
		return fp
	}

	// Build the plan.
	fp.Action = ActionTranscode
	fp.Params = result.Params
	if result.Rule != nil {
		fp.RuleName = result.Rule.Name
	}

	// Compute output path: source rel path with container extension.
	container := result.Params.Container
	if container == "" {
		container = dest.Container
	}
	fp.OutputRel = replaceExt(srcFile.RelPath, "."+container)

	// Destination-level container overrides rule/default.
	if dest.Container != "" {
		fp.Params.Container = dest.Container
		fp.OutputRel = replaceExt(srcFile.RelPath, "."+dest.Container)
	}

	return fp
}

// collectFields gathers all exiftool field names referenced in rules
// (match conditions and filter conditions).
func (p *Planner) collectFields() []string {
	seen := make(map[string]bool)
	var fields []string

	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			fields = append(fields, f)
		}
	}

	for _, rule := range p.cfg.Rules {
		for _, entry := range rule.Match {
			for field := range entry {
				add(field)
			}
		}
		if rule.Filter != nil {
			for _, entry := range rule.Filter.Match {
				for field := range entry.Conditions {
					add(field)
				}
			}
		}
	}

	// Always include common fields for the survey/debug output.
	add("Make")
	add("Model")

	return fields
}
