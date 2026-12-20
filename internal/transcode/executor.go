package transcode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/se0wtf/moulinette/internal/config"
	syncplan "github.com/se0wtf/moulinette/internal/sync"
)

// TempFilePrefix is the prefix for temporary transcode files.
// Files with this prefix are excluded from reconciliation scans.
const TempFilePrefix = ".moulinette-tmp-"

// ProgressInfo describes the current state of a sync execution.
type ProgressInfo struct {
	Phase         string    // "planning", "transcoding", "deleting", "done"
	CurrentFile   string    // relative path of file being transcoded
	FilesTotal    int       // total files to transcode
	FilesDone     int       // files completed (success + failed)
	FilesFailed   int       // files that failed
	BytesTotal    int64     // total source bytes across all files
	BytesDone     int64     // source bytes completed
	CurrentBytes  int64     // bytes written for current file
	CurrentSize   int64     // expected size of current file (source size)
	ElapsedSeconds float64  // seconds since execution started
	ETASeconds    float64   // estimated seconds remaining (-1 if unknown)
}

// Executor executes a sync plan: transcodes files, deletes orphans,
// creates directories. Handles concurrency, atomic writes, and errors.
type Executor struct {
	cfg      *config.Config
	prober   *Prober
	builder  *FFmpegBuilder
	maxConc  int
	writeTimeout time.Duration

	// Callbacks for progress reporting.
	OnTranscodeStart func(file string)
	OnTranscodeDone  func(file string, duration time.Duration, err error)
	OnDelete         func(path string)
	OnLog            func(msg string)
	OnProgress       func(ProgressInfo)

	// Internal progress tracking.
	mu          sync.Mutex
	progress    ProgressInfo
	startTime   time.Time
	fileSizes   map[string]int64 // sourceRel -> source file size
}

// NewExecutor creates an Executor from the config.
func NewExecutor(cfg *config.Config) *Executor {
	maxConc := cfg.Settings.MaxConcurrentTranscodes
	if maxConc <= 0 {
		maxConc = 2
	}

	writeTimeout := time.Duration(cfg.Settings.WriteTimeoutSeconds) * time.Second
	if writeTimeout <= 0 {
		writeTimeout = 300 * time.Second
	}

	return &Executor{
		cfg:          cfg,
		prober:       NewProber(""),
		builder:      NewFFmpegBuilder(""),
		maxConc:      maxConc,
		writeTimeout: writeTimeout,
		OnLog:        func(msg string) {},
		OnProgress:   func(ProgressInfo) {},
		fileSizes:    make(map[string]int64),
	}
}

// ExecuteResult summarizes what happened during execution.
type ExecuteResult struct {
	Transcoded  int
	Failed      int
	Deleted     int
	Skipped     int
	Errors      []string
	Durations   map[string]time.Duration
}

// Execute runs the sync plan. Respects dry-run (plan only, no changes).
func (e *Executor) Execute(plan *syncplan.SyncPlan, dryRun bool) (*ExecuteResult, error) {
	result := &ExecuteResult{
		Durations: make(map[string]time.Duration),
	}

	if dryRun {
		e.OnLog("dry-run: no changes will be made")
		return result, nil
	}

	// Initialize progress tracking.
	e.mu.Lock()
	e.startTime = time.Now()
	e.progress = ProgressInfo{Phase: "transcoding"}
	e.mu.Unlock()

	sourcePath := e.cfg.ResolvePath(e.cfg.Source.Path)

	// Collect file sizes for progress reporting.
	transcodePlans := filterByAction(plan.FilePlans, syncplan.ActionTranscode)
	var totalBytes int64
	for _, fp := range transcodePlans {
		if info, err := os.Stat(fp.SourceAbs); err == nil {
			e.fileSizes[fp.SourceRel] = info.Size()
			totalBytes += info.Size()
		}
	}

	e.mu.Lock()
	e.progress.FilesTotal = len(transcodePlans)
	e.progress.BytesTotal = totalBytes
	e.mu.Unlock()
	e.reportProgress()

	// 1. Create missing directories in destinations.
	if err := e.createDirectories(plan, sourcePath); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("create directories: %v", err))
	}

	// 2. Execute transcodes with bounded concurrency.
	if err := e.executeTranscodes(transcodePlans, sourcePath, result); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("transcode: %v", err))
	}

	// 3. Execute deletions (with mass-delete guard).
	e.mu.Lock()
	e.progress.Phase = "deleting"
	e.mu.Unlock()
	e.reportProgress()

	if err := e.executeDeletions(plan, result); err != nil {
		return result, fmt.Errorf("delete: %w", err)
	}

	e.mu.Lock()
	e.progress.Phase = "done"
	e.mu.Unlock()
	e.reportProgress()

	return result, nil
}

// reportProgress sends the current progress to the OnProgress callback.
func (e *Executor) reportProgress() {
	e.mu.Lock()
	info := e.progress
	if !e.startTime.IsZero() {
		info.ElapsedSeconds = time.Since(e.startTime).Seconds()
		// Simple ETA: if we have done some bytes, estimate based on rate.
		if info.BytesDone > 0 && info.BytesTotal > 0 {
			rate := float64(info.BytesDone) / info.ElapsedSeconds
			if rate > 0 {
				remaining := float64(info.BytesTotal - info.BytesDone)
				info.ETASeconds = remaining / rate
			}
		}
	}
	e.mu.Unlock()
	e.OnProgress(info)
}

// createDirectories ensures the destination folder tree mirrors the source.
func (e *Executor) createDirectories(plan *syncplan.SyncPlan, sourcePath string) error {
	// Collect all unique directories from transcode plans.
	dirs := make(map[string]map[string]bool) // destName -> set of rel dirs

	for _, fp := range plan.FilePlans {
		if fp.Action != syncplan.ActionTranscode {
			continue
		}
		dir := filepath.Dir(fp.OutputRel)
		if dir == "." {
			continue
		}
		if dirs[fp.DestName] == nil {
			dirs[fp.DestName] = make(map[string]bool)
		}
		dirs[fp.DestName][dir] = true
	}

	for destName, relDirs := range dirs {
		dest := e.cfg.DestinationByName(destName)
		if dest == nil {
			continue
		}
		destPath := e.cfg.ResolvePath(dest.Path)
		for relDir := range relDirs {
			absDir := filepath.Join(destPath, relDir)
			if err := os.MkdirAll(absDir, 0o755); err != nil {
				return fmt.Errorf("mkdir %s: %w", absDir, err)
			}
		}
	}

	return nil
}

// executeTranscodes runs transcode jobs with bounded concurrency.
func (e *Executor) executeTranscodes(plans []syncplan.FilePlan, sourcePath string, result *ExecuteResult) error {
	if len(plans) == 0 {
		return nil
	}

	sem := make(chan struct{}, e.maxConc)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, fp := range plans {
		wg.Add(1)
		sem <- struct{}{} // acquire

		go func(fp syncplan.FilePlan) {
			defer wg.Done()
			defer func() { <-sem }() // release

			dest := e.cfg.DestinationByName(fp.DestName)
			if dest == nil {
				mu.Lock()
				result.Failed++
				result.Errors = append(result.Errors, fmt.Sprintf("%s: destination %q not found", fp.SourceRel, fp.DestName))
				mu.Unlock()
				e.mu.Lock()
				e.progress.FilesDone++
				e.progress.FilesFailed++
				e.mu.Unlock()
				e.reportProgress()
				return
			}

			destPath := e.cfg.ResolvePath(dest.Path)
			outputPath := filepath.Join(destPath, fp.OutputRel)

			start := time.Now()

			e.mu.Lock()
			e.progress.CurrentFile = fp.SourceRel
			e.progress.CurrentSize = e.fileSizes[fp.SourceRel]
			e.progress.CurrentBytes = 0
			e.mu.Unlock()
			e.reportProgress()

			e.OnTranscodeStart(fp.SourceRel)

			err := e.transcodeOne(fp.SourceAbs, outputPath, fp.Params)

			duration := time.Since(start)
			e.OnTranscodeDone(fp.SourceRel, duration, err)

			mu.Lock()
			if err != nil {
				result.Failed++
				result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", fp.SourceRel, err))
			} else {
				result.Transcoded++
				result.Durations[fp.SourceRel] = duration
			}
			mu.Unlock()

			e.mu.Lock()
			e.progress.FilesDone++
			if err != nil {
				e.progress.FilesFailed++
			} else {
				e.progress.BytesDone += e.fileSizes[fp.SourceRel]
			}
			e.progress.CurrentFile = ""
			e.mu.Unlock()
			e.reportProgress()
		}(fp)
	}

	wg.Wait()
	return nil
}

// transcodeOne executes a single ffmpeg transcode with atomic write.
//
// 1. Probe source for frame rate, timecode, resolution.
// 2. Build ffmpeg command from resolved params + probe data.
// 3. Write to sibling temp file.
// 4. On success: atomic rename to final path.
// 5. On failure: delete temp file, preserve existing output.
func (e *Executor) transcodeOne(sourcePath, outputPath string, params syncplan.ResolvedParams) error {
	// 1. Probe source.
	probe, err := e.prober.Probe(sourcePath)
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}

	// 2. Ensure output directory exists.
	outputDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	// 3. Build temp file path (sibling of output, same filesystem).
	tempPath := filepath.Join(outputDir, TempFilePrefix+filepath.Base(outputPath))

	// Clean up any stale temp file.
	os.Remove(tempPath)

	// 4. Build and run ffmpeg.
	args := e.builder.BuildArgs(sourcePath, tempPath, params, probe)

	ctx, cancel := context.WithTimeout(context.Background(), e.writeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.builder.Binary(), args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		os.Remove(tempPath) // clean up partial file
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("ffmpeg timed out after %v", e.writeTimeout)
		}
		return fmt.Errorf("ffmpeg: %w\n%s", err, truncateOutput(output))
	}

	// 5. Validate output exists and is non-empty.
	info, err := os.Stat(tempPath)
	if err != nil {
		return fmt.Errorf("output file not created: %w", err)
	}
	if info.Size() == 0 {
		os.Remove(tempPath)
		return fmt.Errorf("output file is empty")
	}

	// 6. Atomic rename.
	if err := os.Rename(tempPath, outputPath); err != nil {
		os.Remove(tempPath)
		return fmt.Errorf("rename: %w", err)
	}

	return nil
}

// executeDeletions removes orphaned destination files.
func (e *Executor) executeDeletions(plan *syncplan.SyncPlan, result *ExecuteResult) error {
	if len(plan.Deletes) == 0 {
		return nil
	}

	// Mass-delete guard.
	if plan.MassDeleteRequired {
		e.OnLog(fmt.Sprintf("mass delete blocked: %d files exceed threshold (confirmation required)", len(plan.Deletes)))
		result.Skipped += len(plan.Deletes)
		return fmt.Errorf("mass delete requires confirmation: %d files exceed threshold", len(plan.Deletes))
	}

	for _, del := range plan.Deletes {
		e.OnDelete(del.AbsPath)
		if err := os.Remove(del.AbsPath); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("delete %s: %v", del.RelPath, err))
			continue
		}
		result.Deleted++

		// Clean up empty parent directories up to the destination root.
		e.cleanEmptyDirs(del)
	}

	return nil
}

// cleanEmptyDirs removes empty parent directories after deletion.
func (e *Executor) cleanEmptyDirs(del syncplan.DeletePlan) {
	dest := e.cfg.DestinationByName(del.DestName)
	if dest == nil {
		return
	}
	destRoot := e.cfg.ResolvePath(dest.Path)

	dir := filepath.Dir(del.AbsPath)
	for dir != destRoot && dir != "/" && dir != "." {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			break
		}
		os.Remove(dir)
		dir = filepath.Dir(dir)
	}
}

// CleanupTempFiles removes abandoned temp files from a directory tree.
// Called on startup to clean up after crashes (ADR 0006).
func (e *Executor) CleanupTempFiles(root string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip errors
		}
		if info.IsDir() {
			return nil
		}
		if len(filepath.Base(path)) > len(TempFilePrefix) &&
			filepath.Base(path)[:len(TempFilePrefix)] == TempFilePrefix {
			e.OnLog(fmt.Sprintf("cleaning up stale temp file: %s", path))
			os.Remove(path)
		}
		return nil
	})
}

func filterByAction(plans []syncplan.FilePlan, action syncplan.Action) []syncplan.FilePlan {
	var out []syncplan.FilePlan
	for _, p := range plans {
		if p.Action == action {
			out = append(out, p)
		}
	}
	return out
}

func truncateOutput(output []byte) string {
	const maxLen = 500
	s := string(output)
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}
