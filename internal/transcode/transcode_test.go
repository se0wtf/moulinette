package transcode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/se0wtf/moulinette/internal/config"
	syncplan "github.com/se0wtf/moulinette/internal/sync"
)

func TestParseFrameRate(t *testing.T) {
	tests := []struct {
		input    string
		expected float64
	}{
		{"24000/1001", 23.976023976023978},
		{"30000/1001", 29.97002997002997},
		{"25/1", 25.0},
		{"24", 24.0},
		{"60/1", 60.0},
		{"0/0", 0},
		{"", 0},
	}
	for _, tt := range tests {
		got := parseFrameRate(tt.input)
		if tt.expected == 0 {
			if got != 0 {
				t.Errorf("parseFrameRate(%q) = %f, want 0", tt.input, got)
			}
			continue
		}
		if got < tt.expected-0.001 || got > tt.expected+0.001 {
			t.Errorf("parseFrameRate(%q) = %f, want %f", tt.input, got, tt.expected)
		}
	}
}

func TestScaleExpression(t *testing.T) {
	tests := []struct {
		name       string
		resolution string
		probe      *ProbeResult
		expected   string
	}{
		{
			name:       "4K to 1080p",
			resolution: "1080p",
			probe:      &ProbeResult{Width: 3840, Height: 2160},
			expected:   "scale=-2:1080",
		},
		{
			name:       "1080p to 1080p (no upscale)",
			resolution: "1080p",
			probe:      &ProbeResult{Width: 1920, Height: 1080},
			expected:   "",
		},
		{
			name:       "720p to 1080p (no upscale)",
			resolution: "1080p",
			probe:      &ProbeResult{Width: 1280, Height: 720},
			expected:   "",
		},
		{
			name:       "4K to 720p",
			resolution: "720p",
			probe:      &ProbeResult{Width: 3840, Height: 2160},
			expected:   "scale=-2:720",
		},
		{
			name:       "empty resolution",
			resolution: "",
			probe:      &ProbeResult{Width: 3840, Height: 2160},
			expected:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scaleExpression(tt.resolution, tt.probe)
			if got != tt.expected {
				t.Errorf("scaleExpression(%q) = %q, want %q", tt.resolution, got, tt.expected)
			}
		})
	}
}

func TestBuildArgs_Basic(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		KeepFramerate: true,
		KeepTimecode:  true,
		Container:     "mp4",
		Codec:         "hevc",
		Resolution:    "1080p",
		CRF:           23,
		Audio:         "copy",
	}
	probe := &ProbeResult{
		FrameRate:      "24000/1001",
		FrameRateFloat: 23.976,
		Timecode:       "01:00:00:00",
		Width:          3840,
		Height:         2160,
		HasVideo:       true,
		HasAudio:       true,
	}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	// Check key arguments are present.
	checks := []string{
		"-i /source/clip.mov",
		"-map 0:v:0",
		"-map 0:a:0?",
		"-map_metadata 0",
		"-c:v libx265",
		"-crf 23",
		"-r 24000/1001",
		"-timecode 01:00:00:00",
		"-c:a copy",
		"scale=-2:1080",
		"format=yuv420p",
		"/dest/clip.mp4",
	}
	for _, check := range checks {
		if !strings.Contains(argStr, check) {
			t.Errorf("args missing %q\ngot: %s", check, argStr)
		}
	}
}

func TestBuildArgs_WithLUT(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		Codec:      "hevc",
		Resolution: "1080p",
		CRF:        23,
		Audio:      "copy",
		ApplyLUT:   "/config/luts/gopro.cube",
	}
	probe := &ProbeResult{Width: 1920, Height: 1080, HasVideo: true}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	if !strings.Contains(argStr, "lut3d") {
		t.Error("expected lut3d filter in args")
	}
	if !strings.Contains(argStr, "gopro.cube") {
		t.Error("expected LUT path in args")
	}
}

func TestBuildArgs_WithDenoise(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		Codec:        "hevc",
		Resolution:   "1080p",
		CRF:          23,
		Audio:        "copy",
		ApplyDenoise: true,
	}
	probe := &ProbeResult{Width: 1920, Height: 1080, HasVideo: true}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	if !strings.Contains(argStr, "hqdn3d") {
		t.Error("expected hqdn3d filter in args")
	}
}

func TestBuildArgs_NoFrameRatePreservation(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		KeepFramerate: false,
		Codec:         "hevc",
		CRF:           23,
		Audio:         "copy",
	}
	probe := &ProbeResult{
		FrameRate: "24000/1001",
		Width:     1920,
		Height:    1080,
		HasVideo:  true,
	}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	if strings.Contains(argStr, "-r 24000/1001") {
		t.Error("should not include -r when keep_framerate is false")
	}
}

func TestBuildArgs_NoTimecodePreservation(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		KeepTimecode: false,
		Codec:        "hevc",
		CRF:          23,
		Audio:        "copy",
	}
	probe := &ProbeResult{
		Timecode: "01:00:00:00",
		Width:    1920,
		Height:   1080,
		HasVideo: true,
	}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	if strings.Contains(argStr, "-timecode") {
		t.Error("should not include -timecode when keep_timecode is false")
	}
}

func TestBuildArgs_H264(t *testing.T) {
	b := NewFFmpegBuilder("ffmpeg", "")
	params := syncplan.ResolvedParams{
		Codec: "h264",
		CRF:   20,
		Audio: "copy",
	}
	probe := &ProbeResult{Width: 1920, Height: 1080, HasVideo: true}

	args := b.BuildArgs("/source/clip.mov", "/dest/clip.mp4", params, probe)
	argStr := strings.Join(args, " ")

	if !strings.Contains(argStr, "-c:v libx264") {
		t.Error("expected libx264 for h264 codec")
	}
}

func TestEscapeFilterPath(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"/path/to/lut.cube", "/path/to/lut.cube"},
		{"/path/with'quote/lut.cube", `/path/with'\''quote/lut.cube`},
	}
	for _, tt := range tests {
		got := escapeFilterPath(tt.input)
		if got != tt.expected {
			t.Errorf("escapeFilterPath(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestTempFilePath(t *testing.T) {
	// Temp file should be a sibling of the output file.
	outputPath := "/dest/videos/clip.mp4"
	tempPath := filepath.Join(filepath.Dir(outputPath), TempFilePrefix+filepath.Base(outputPath))
	expected := "/dest/videos/.moulinette-tmp-clip.mp4"
	if tempPath != expected {
		t.Errorf("temp path = %q, want %q", tempPath, expected)
	}
}

func TestExecutor_CleanupTempFiles(t *testing.T) {
	root := t.TempDir()

	// Create some temp files and normal files.
	os.WriteFile(filepath.Join(root, TempFilePrefix+"clip.mp4"), []byte("temp"), 0o644)
	os.WriteFile(filepath.Join(root, "normal.mp4"), []byte("normal"), 0o644)
	subdir := filepath.Join(root, "subdir")
	os.MkdirAll(subdir, 0o755)
	os.WriteFile(filepath.Join(subdir, TempFilePrefix+"other.mov"), []byte("temp"), 0o644)

	cfg := &config.Config{}
	e := NewExecutor(cfg)

	if err := e.CleanupTempFiles(root); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}

	// Temp files should be gone.
	if _, err := os.Stat(filepath.Join(root, TempFilePrefix+"clip.mp4")); !os.IsNotExist(err) {
		t.Error("temp file should be removed")
	}
	if _, err := os.Stat(filepath.Join(subdir, TempFilePrefix+"other.mov")); !os.IsNotExist(err) {
		t.Error("nested temp file should be removed")
	}

	// Normal files should remain.
	if _, err := os.Stat(filepath.Join(root, "normal.mp4")); err != nil {
		t.Error("normal file should not be removed")
	}
}

func TestExecutor_DryRun(t *testing.T) {
	cfg := &config.Config{
		Settings: config.Settings{MaxConcurrentTranscodes: 2},
	}
	e := NewExecutor(cfg)

	plan := &syncplan.SyncPlan{
		FilePlans: []syncplan.FilePlan{
			{Action: syncplan.ActionTranscode, SourceRel: "clip.mp4", DestName: "immich"},
		},
		Deletes: []syncplan.DeletePlan{
			{DestName: "immich", RelPath: "orphan.mp4", AbsPath: "/tmp/orphan.mp4"},
		},
	}

	result, err := e.Execute(plan, true) // dryRun=true
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if result.Transcoded != 0 {
		t.Error("dry-run should not transcode")
	}
	if result.Deleted != 0 {
		t.Error("dry-run should not delete")
	}
}

func TestExecutor_MassDeleteBlocked(t *testing.T) {
	root := t.TempDir()
	destDir := filepath.Join(root, "dest")
	os.MkdirAll(destDir, 0o755)

	// Create orphaned files.
	for i := 0; i < 15; i++ {
		os.WriteFile(filepath.Join(destDir, fmt.Sprintf("orphan%d.mp4", i)), []byte("x"), 0o644)
	}

	trueVal := true
	cfg := &config.Config{
		Source: config.Source{Path: filepath.Join(root, "source")},
		Settings: config.Settings{
			MassDeleteThreshold:     10,
			TranscodeOnlyMatched:    &trueVal,
		},
		Destinations: []config.Destination{
			{Name: "immich", Path: destDir, Type: "normal", Container: "mp4"},
		},
	}
	e := NewExecutor(cfg)

	deletes := make([]syncplan.DeletePlan, 15)
	for i := 0; i < 15; i++ {
		deletes[i] = syncplan.DeletePlan{
			DestName: "immich",
			RelPath:  fmt.Sprintf("orphan%d.mp4", i),
			AbsPath:  filepath.Join(destDir, fmt.Sprintf("orphan%d.mp4", i)),
		}
	}

	plan := &syncplan.SyncPlan{
		Deletes:             deletes,
		DeleteCount:         15,
		MassDeleteRequired:  true,
	}

	result, err := e.Execute(plan, false)
	if err == nil {
		t.Error("expected mass delete to be blocked")
	}
	if result.Deleted != 0 {
		t.Error("no files should be deleted when mass delete is blocked")
	}
}

func TestFilterByAction(t *testing.T) {
	plans := []syncplan.FilePlan{
		{Action: syncplan.ActionTranscode, SourceRel: "a.mp4"},
		{Action: syncplan.ActionSkip, SourceRel: "b.mp4"},
		{Action: syncplan.ActionTranscode, SourceRel: "c.mp4"},
		{Action: syncplan.ActionError, SourceRel: "d.mp4"},
	}

	transcodes := filterByAction(plans, syncplan.ActionTranscode)
	if len(transcodes) != 2 {
		t.Errorf("expected 2 transcodes, got %d", len(transcodes))
	}

	skips := filterByAction(plans, syncplan.ActionSkip)
	if len(skips) != 1 {
		t.Errorf("expected 1 skip, got %d", len(skips))
	}
}
