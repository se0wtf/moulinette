package transcode

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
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

// maxErrorOutputBytes is the max ffmpeg stderr captured in error messages.
const maxErrorOutputBytes = 4096

// ProgressInfo describes the current state of a sync execution.
type ProgressInfo struct {
	Phase          string  // "planning", "transcoding", "deleting", "done"
	CurrentFile    string  // relative path of file being transcoded
	FilesTotal     int     // total unique transcode jobs
	FilesDone      int     // jobs completed (success + failed)
	FilesFailed    int     // jobs that failed
	CopiesTotal    int     // total file copies (dedup destinations)
	CopiesDone     int     // copies completed
	BytesTotal     int64   // total source bytes across unique jobs
	BytesDone      int64   // source bytes completed
	ElapsedSeconds float64 // seconds since execution started
	ETASeconds     float64 // estimated seconds remaining (-1 if unknown)
	TranscodeRate  float64 // rolling average: source bytes per second
}

// Executor executes a sync plan: transcodes files, deletes orphans,
// creates directories. Handles concurrency, atomic writes, and errors.
type Executor struct {
	cfg          *config.Config
	prober       *Prober
	builder      *FFmpegBuilder
	maxConc      int
	writeTimeout time.Duration

	// Callbacks for progress reporting.
	OnTranscodeStart func(file string)
	OnTranscodeDone  func(file string, duration time.Duration, err error)
	OnCopy           func(src, dst string)
	OnDelete         func(path string)
	OnLog            func(msg string)
	OnProgress       func(ProgressInfo)

	// Internal progress tracking.
	mu           sync.Mutex
	progress     ProgressInfo
	startTime    time.Time
	fileSizes    map[string]int64   // sourceRel -> source file size
	rateSamples  []float64           // rolling transcode rate samples (bytes/sec)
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
		builder:      NewFFmpegBuilder("", cfg.Settings.HardwareAccel),
		maxConc:      maxConc,
		writeTimeout: writeTimeout,
		OnLog:        func(msg string) {},
		OnCopy:       func(src, dst string) {},
		OnProgress:   func(ProgressInfo) {},
		fileSizes:    make(map[string]int64),
		rateSamples:  make([]float64, 0, 20),
	}
}

// ExecuteResult summarizes what happened during execution.
type ExecuteResult struct {
	Transcoded  int
	Copied      int
	Failed      int
	Deleted     int
	Skipped     int
	Errors      []string
	Durations   map[string]time.Duration
}

// transcodeJob groups file plans that share identical encoding parameters.
// All plans in a group produce byte-identical output — transcode once, copy to the rest.
type transcodeJob struct {
	sourceRel  string
	sourceAbs  string
	paramsHash string
	params     syncplan.ResolvedParams
	outputs    []jobOutput // destinations to write to
}

type jobOutput struct {
	destName   string
	outputRel  string
	outputPath string // absolute, resolved at execution time
}

// paramsHash computes a stable hash of the encoding-relevant params.
func paramsHash(p syncplan.ResolvedParams) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%d|%s|%s|%t|%t|%t|%s|%t",
		p.Codec, p.Resolution, p.CRF, p.Audio, p.Container,
		p.KeepFramerate, p.KeepAspectRatio, p.KeepTimecode,
		p.ApplyLUT, p.ApplyDenoise)
	return fmt.Sprintf("%x", h.Sum(nil))[:16]
}

// groupJobs deduplicates transcode plans by (source file, params hash).
// Plans with identical source + params produce identical output — one transcode, N copies.
func groupJobs(plans []syncplan.FilePlan, cfg *config.Config) []transcodeJob {
	groups := make(map[string]*transcodeJob)
	var order []string

	for _, fp := range plans {
		h := paramsHash(fp.Params)
		key := fp.SourceAbs + ":" + h

		dest := cfg.DestinationByName(fp.DestName)
		if dest == nil {
			continue
		}
		destPath := cfg.ResolvePath(dest.Path)
		outputPath := filepath.Join(destPath, fp.OutputRel)

		if g, ok := groups[key]; ok {
			g.outputs = append(g.outputs, jobOutput{
				destName:   fp.DestName,
				outputRel:  fp.OutputRel,
				outputPath: outputPath,
			})
		} else {
			groups[key] = &transcodeJob{
				sourceRel:  fp.SourceRel,
				sourceAbs:  fp.SourceAbs,
				paramsHash: h,
				params:     fp.Params,
				outputs: []jobOutput{{
					destName:   fp.DestName,
					outputRel:  fp.OutputRel,
					outputPath: outputPath,
				}},
			}
			order = append(order, key)
		}
	}

	jobs := make([]transcodeJob, 0, len(order))
	for _, key := range order {
		jobs = append(jobs, *groups[key])
	}
	return jobs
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
	e.progress = ProgressInfo{Phase: "transcoding", ETASeconds: -1}
	e.mu.Unlock()

	sourcePath := e.cfg.ResolvePath(e.cfg.Source.Path)

	// Group transcode plans by (source, params) for dedup.
	transcodePlans := filterByAction(plan.FilePlans, syncplan.ActionTranscode)
	jobs := groupJobs(transcodePlans, e.cfg)

	// Collect file sizes and count total copies.
	var totalBytes int64
	totalCopies := 0
	for _, job := range jobs {
		if info, err := os.Stat(job.sourceAbs); err == nil {
			e.fileSizes[job.sourceRel] = info.Size()
			totalBytes += info.Size()
		}
		totalCopies += len(job.outputs) - 1 // first output is the transcode, rest are copies
	}

	e.mu.Lock()
	e.progress.FilesTotal = len(jobs)
	e.progress.BytesTotal = totalBytes
	e.progress.CopiesTotal = totalCopies
	e.mu.Unlock()
	e.reportProgress()

	if hw := e.builder.HardwareAccel(); hw != "" {
		e.OnLog(fmt.Sprintf("hardware acceleration: %s", hw))
	}
	if len(jobs) < len(transcodePlans) {
		e.OnLog(fmt.Sprintf("dedup: %d transcodes → %d unique jobs (%d copies saved)",
			len(transcodePlans), len(jobs), len(transcodePlans)-len(jobs)))
	}

	// 1. Create missing directories in destinations.
	if err := e.createDirectories(plan, sourcePath); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("create directories: %v", err))
	}

	// 2. Execute transcode jobs with bounded concurrency.
	if err := e.executeJobs(jobs, result); err != nil {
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

		// ETA based on rolling average transcode rate (source bytes / second).
		if len(e.rateSamples) > 0 && info.BytesTotal > info.BytesDone {
			var sum float64
			for _, r := range e.rateSamples {
				sum += r
			}
			avgRate := sum / float64(len(e.rateSamples))
			info.TranscodeRate = avgRate
			if avgRate > 0 {
				remaining := float64(info.BytesTotal - info.BytesDone)
				info.ETASeconds = remaining / avgRate
			}
		}
	}
	e.mu.Unlock()
	e.OnProgress(info)
}

// addRateSample records a completed job's transcode rate for ETA estimation.
func (e *Executor) addRateSample(sourceBytes int64, duration time.Duration) {
	if duration <= 0 || sourceBytes <= 0 {
		return
	}
	rate := float64(sourceBytes) / duration.Seconds()
	e.mu.Lock()
	// Rolling window: keep last 20 samples.
	if len(e.rateSamples) >= 20 {
		e.rateSamples = e.rateSamples[1:]
	}
	e.rateSamples = append(e.rateSamples, rate)
	e.mu.Unlock()
}

// createDirectories ensures the destination folder tree mirrors the source.
func (e *Executor) createDirectories(plan *syncplan.SyncPlan, sourcePath string) error {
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

// executeJobs runs deduplicated transcode jobs with bounded concurrency.
// Each job transcodes once to the first output, then copies to remaining outputs.
func (e *Executor) executeJobs(jobs []transcodeJob, result *ExecuteResult) error {
	if len(jobs) == 0 {
		return nil
	}

	sem := make(chan struct{}, e.maxConc)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, job := range jobs {
		wg.Add(1)
		sem <- struct{}{} // acquire

		go func(job transcodeJob) {
			defer wg.Done()
			defer func() { <-sem }() // release

			start := time.Now()

			e.mu.Lock()
			e.progress.CurrentFile = job.sourceRel
			e.mu.Unlock()
			e.reportProgress()

			e.OnTranscodeStart(job.sourceRel)

			// Transcode to the first output path.
			primaryOutput := job.outputs[0]
			err := e.transcodeOne(job.sourceAbs, primaryOutput.outputPath, job.params)

			duration := time.Since(start)

			mu.Lock()
			if err != nil {
				result.Failed += len(job.outputs)
				result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", job.sourceRel, err))
				mu.Unlock()
				e.OnTranscodeDone(job.sourceRel, duration, err)

				e.mu.Lock()
				e.progress.FilesDone++
				e.progress.FilesFailed++
				e.progress.CurrentFile = ""
				e.mu.Unlock()
				e.reportProgress()
				return
			}

			result.Transcoded++
			result.Durations[job.sourceRel] = duration
			mu.Unlock()

			e.OnTranscodeDone(job.sourceRel, duration, nil)
			e.addRateSample(e.fileSizes[job.sourceRel], duration)

			// Copy to remaining destinations.
			for _, output := range job.outputs[1:] {
				if err := e.copyFile(primaryOutput.outputPath, output.outputPath); err != nil {
					mu.Lock()
					result.Failed++
					result.Errors = append(result.Errors, fmt.Sprintf("%s → %s: copy: %v", job.sourceRel, output.destName, err))
					mu.Unlock()
				} else {
					mu.Lock()
					result.Copied++
					mu.Unlock()
					e.OnCopy(primaryOutput.outputPath, output.outputPath)
				}

				e.mu.Lock()
				e.progress.CopiesDone++
				e.mu.Unlock()
			}

			e.mu.Lock()
			e.progress.FilesDone++
			e.progress.BytesDone += e.fileSizes[job.sourceRel]
			e.progress.CurrentFile = ""
			e.mu.Unlock()
			e.reportProgress()
		}(job)
	}

	wg.Wait()
	return nil
}

// copyFile copies a file from src to dst, creating parent directories.
// Uses atomic write: copy to temp file, then rename.
func (e *Executor) copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	tempPath := filepath.Join(filepath.Dir(dst), TempFilePrefix+filepath.Base(dst))
	os.Remove(tempPath)

	srcFile, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open src: %w", err)
	}
	defer srcFile.Close()

	dstFile, err := os.OpenFile(tempPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create dst: %w", err)
	}

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		dstFile.Close()
		os.Remove(tempPath)
		return fmt.Errorf("copy: %w", err)
	}
	dstFile.Close()

	if err := os.Rename(tempPath, dst); err != nil {
		os.Remove(tempPath)
		return fmt.Errorf("rename: %w", err)
	}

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
	s := string(output)
	if len(s) > maxErrorOutputBytes {
		// Keep the tail — ffmpeg errors are at the end.
		return "..." + s[len(s)-maxErrorOutputBytes:]
	}
	return s
}
