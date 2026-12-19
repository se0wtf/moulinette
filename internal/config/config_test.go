package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig writes content to a temp config file and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "moulinette.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

const minimalValid = `
source:
  path: "/source"
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  destinations:
    - "immich"
rules: []
`

func TestLoad_MinimalValid(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalValid))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Path != "/source" {
		t.Errorf("Source.Path = %q, want /source", cfg.Source.Path)
	}
	if len(cfg.Destinations) != 1 {
		t.Fatalf("len(Destinations) = %d, want 1", len(cfg.Destinations))
	}
	d := cfg.Destinations[0]
	if d.Name != "immich" || d.Path != "/dest/immich" || d.Type != "normal" || d.Container != "mp4" {
		t.Errorf("Destination = %+v", d)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestLoad_ParsesExampleFile(t *testing.T) {
	// The repo's example config must parse and validate cleanly. This is the
	// primary acceptance criterion for the config schema.
	cfg, err := Load("../../moulinette.yaml.example")
	if err != nil {
		t.Fatalf("Load example: %v", err)
	}

	if cfg.Source.Path != "/source" {
		t.Errorf("Source.Path = %q", cfg.Source.Path)
	}
	if len(cfg.Destinations) != 2 {
		t.Errorf("len(Destinations) = %d, want 2", len(cfg.Destinations))
	}
	if len(cfg.Rules) != 6 {
		t.Errorf("len(Rules) = %d, want 6", len(cfg.Rules))
	}
	if !cfg.Settings.OnlyMatched() {
		t.Error("Settings.OnlyMatched() = false, want true (default)")
	}
	if cfg.Settings.MaxConcurrentTranscodes != 2 {
		t.Errorf("MaxConcurrentTranscodes = %d, want 2", cfg.Settings.MaxConcurrentTranscodes)
	}
	if cfg.Default.Transcode.Codec != "hevc" {
		t.Errorf("Default.Transcode.Codec = %q", cfg.Default.Transcode.Codec)
	}
	if cfg.Default.Transcode.CRF != 23 {
		t.Errorf("Default.Transcode.CRF = %d, want 23", cfg.Default.Transcode.CRF)
	}

	// Spot-check the first rule's match and filter structure.
	r := cfg.Rules[0]
	if r.Name != "GoPro HERO13 Black → Immich" {
		t.Errorf("Rules[0].Name = %q", r.Name)
	}
	if len(r.Match) != 1 {
		t.Fatalf("Rules[0].Match len = %d", len(r.Match))
	}
	if r.Match[0]["Make"] != "GoPro" || r.Match[0]["Model"] != "HERO13 Black" {
		t.Errorf("Rules[0].Match[0] = %v", r.Match[0])
	}
	if r.Filter == nil {
		t.Fatal("Rules[0].Filter is nil")
	}
	if len(r.Filter.Match) != 3 {
		t.Fatalf("Rules[0].Filter.Match len = %d, want 3", len(r.Filter.Match))
	}

	// Filter entry 0: ColorMode condition + apply_lut action.
	fe := r.Filter.Match[0]
	if fe.Conditions["ColorMode"] != "GPLOG2" {
		t.Errorf("filter[0].Conditions[ColorMode] = %q", fe.Conditions["ColorMode"])
	}
	if fe.ApplyLUT != "./luts/gopro-gplog2-to-rec709.cube" {
		t.Errorf("filter[0].ApplyLUT = %q", fe.ApplyLUT)
	}
	if fe.ApplyNoiseReduction {
		t.Error("filter[0].ApplyNoiseReduction = true, want false")
	}

	// Filter entry 2: ISO condition + apply_noise_reduction action.
	fe2 := r.Filter.Match[2]
	if fe2.Conditions["ISO"] != "800+" {
		t.Errorf("filter[2].Conditions[ISO] = %q", fe2.Conditions["ISO"])
	}
	if !fe2.ApplyNoiseReduction {
		t.Error("filter[2].ApplyNoiseReduction = false, want true")
	}
	if fe2.ApplyLUT != "" {
		t.Errorf("filter[2].ApplyLUT = %q, want empty", fe2.ApplyLUT)
	}

	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate example: %v", err)
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	_, err := Load(writeConfig(t, "source: [unclosed"))
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Errorf("error = %q, want it to mention parse config", err.Error())
	}
}

func TestLoad_MissingFile(t *testing.T) {
	_, err := Load("/nonexistent/path/config.yaml")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestLoad_MatchEntryNonStringValues(t *testing.T) {
	// Numeric and boolean match values must be normalized to strings.
	content := `
source:
  path: "/source"
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
rules:
  - name: "numeric match"
    match:
      - ISO: 800
        Flagged: true
    destinations: ["immich"]
`
	cfg, err := Load(writeConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	m := cfg.Rules[0].Match[0]
	if m["ISO"] != "800" {
		t.Errorf("ISO = %q, want %q", m["ISO"], "800")
	}
	if m["Flagged"] != "true" {
		t.Errorf("Flagged = %q, want %q", m["Flagged"], "true")
	}
}

func TestLoad_RuleOverrides(t *testing.T) {
	content := `
source:
  path: "/source"
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  keep_framerate: true
  keep_timecode: true
  container: "mp4"
  transcode:
    codec: "hevc"
    resolution: "1080p"
    crf: 23
    audio: "copy"
  destinations: ["immich"]
rules:
  - name: "override rule"
    match:
      - Make: "DJI"
    keep_timecode: false
    container: "mov"
    transcode:
      crf: 28
    destinations: ["immich"]
`
	cfg, err := Load(writeConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	r := cfg.Rules[0]
	if r.KeepTimecode == nil || *r.KeepTimecode != false {
		t.Error("KeepTimecode should be explicit false")
	}
	if r.KeepFramerate != nil {
		t.Error("KeepFramerate should be nil (unset → inherit)")
	}
	if r.Container != "mov" {
		t.Errorf("Container = %q, want mov", r.Container)
	}
	if r.Transcode == nil {
		t.Fatal("Transcode override is nil")
	}
	if r.Transcode.CRF != 28 {
		t.Errorf("Transcode.CRF = %d, want 28", r.Transcode.CRF)
	}
	// Unset fields within the transcode override are zero-valued;
	// inheritance resolution happens at match time (Phase 2).
}

func TestSettings_OnlyMatchedDefault(t *testing.T) {
	var s Settings
	if !s.OnlyMatched() {
		t.Error("unset TranscodeOnlyMatched should default to true")
	}
	f := false
	s.TranscodeOnlyMatched = &f
	if s.OnlyMatched() {
		t.Error("explicit false should return false")
	}
	tr := true
	s.TranscodeOnlyMatched = &tr
	if !s.OnlyMatched() {
		t.Error("explicit true should return true")
	}
}

func TestResolvePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(minimalValid), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	// Relative path resolves against config dir.
	got := cfg.ResolvePath("./luts/foo.cube")
	want := filepath.Join(dir, "luts/foo.cube")
	if got != want {
		t.Errorf("ResolvePath(relative) = %q, want %q", got, want)
	}

	// Absolute path passes through (cleaned).
	got = cfg.ResolvePath("/abs/path/../x.cube")
	if got != "/abs/x.cube" {
		t.Errorf("ResolvePath(absolute) = %q, want /abs/x.cube", got)
	}
}

func TestDestinationByName(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalValid))
	if err != nil {
		t.Fatal(err)
	}
	if d := cfg.DestinationByName("immich"); d == nil {
		t.Error("DestinationByName(immich) = nil")
	}
	if d := cfg.DestinationByName("nope"); d != nil {
		t.Errorf("DestinationByName(nope) = %v, want nil", d)
	}
}
