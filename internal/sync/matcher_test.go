package sync

import (
	"testing"

	"github.com/se0wtf/moulinette/internal/config"
)

func testConfig() *config.Config {
	trueVal := true
	falseVal := false
	return &config.Config{
		Source: config.Source{Path: "/source"},
		Settings: config.Settings{
			TranscodeOnlyMatched: &trueVal,
		},
		Destinations: []config.Destination{
			{Name: "immich", Path: "/dest/immich", Type: "normal", Container: "mp4"},
			{Name: "resolve", Path: "/dest/resolve", Type: "sshfs", Container: "mp4"},
		},
		Default: config.Default{
			KeepFramerate:   true,
			KeepAspectRatio: true,
			KeepTimecode:    true,
			Container:       "mp4",
			Transcode: config.TranscodeParams{
				Codec:      "hevc",
				Resolution: "1080p",
				CRF:        23,
				Audio:      "copy",
			},
			Destinations: []string{"immich", "resolve"},
		},
		Rules: []config.Rule{
			{
				Name: "GoPro → Immich",
				Match: []config.MatchEntry{
					{"Make": "GoPro", "Model": "HERO13 Black"},
				},
				Filter: &config.Filter{
					Match: []config.FilterEntry{
						{
							Conditions: map[string]string{"ColorMode": "GPLOG2"},
							ApplyLUT:   "./luts/gopro.cube",
						},
						{
							Conditions:          map[string]string{"ISO": "800+"},
							ApplyNoiseReduction: true,
						},
					},
				},
				Destinations: []string{"immich"},
			},
			{
				Name: "GoPro → Resolve",
				Match: []config.MatchEntry{
					{"Make": "GoPro", "Model": "HERO13 Black"},
				},
				Destinations: []string{"resolve"},
			},
			{
				Name: "DJI → Immich",
				Match: []config.MatchEntry{
					{"Make": "DJI"},
				},
				Destinations:   []string{"immich"},
				KeepFramerate:  &falseVal,
			},
		},
	}
}

func TestMatcher_RuleMatch(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	meta := map[string]string{
		"Make":      "GoPro",
		"Model":     "HERO13 Black",
		"ColorMode": "GPLOG2",
		"ISO":       "1000",
	}

	result := m.Match(meta, "immich")
	if !result.Matched {
		t.Fatal("expected match")
	}
	if result.Rule.Name != "GoPro → Immich" {
		t.Errorf("expected GoPro → Immich, got %s", result.Rule.Name)
	}
	if result.Params.ApplyLUT == "" {
		t.Error("expected LUT to be applied")
	}
	if !result.Params.ApplyDenoise {
		t.Error("expected denoise to be applied (ISO 1000 >= 800)")
	}
}

func TestMatcher_PerDestination(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	meta := map[string]string{
		"Make":      "GoPro",
		"Model":     "HERO13 Black",
		"ColorMode": "GPLOG2",
	}

	// Same video, different destinations → different rules.
	resultImmich := m.Match(meta, "immich")
	resultResolve := m.Match(meta, "resolve")

	if resultImmich.Rule.Name != "GoPro → Immich" {
		t.Errorf("immich: expected GoPro → Immich, got %s", resultImmich.Rule.Name)
	}
	if resultResolve.Rule.Name != "GoPro → Resolve" {
		t.Errorf("resolve: expected GoPro → Resolve, got %s", resultResolve.Rule.Name)
	}

	// Immich gets LUT, resolve doesn't.
	if resultImmich.Params.ApplyLUT == "" {
		t.Error("immich should have LUT")
	}
	if resultResolve.Params.ApplyLUT != "" {
		t.Error("resolve should not have LUT")
	}
}

func TestMatcher_NoMatch(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	meta := map[string]string{
		"Make":  "Samsung",
		"Model": "Galaxy S24",
	}

	result := m.Match(meta, "immich")
	if result.Matched {
		t.Error("expected no match for Samsung")
	}
}

func TestMatcher_FirstMatchWins(t *testing.T) {
	cfg := testConfig()
	// Add a second GoPro rule that should NOT match (first wins).
	cfg.Rules = append(cfg.Rules, config.Rule{
		Name:         "GoPro Second (should not match)",
		Match:        []config.MatchEntry{{"Make": "GoPro"}},
		Destinations: []string{"immich"},
	})

	m := NewMatcher(cfg)
	meta := map[string]string{"Make": "GoPro", "Model": "HERO13 Black"}

	result := m.Match(meta, "immich")
	if result.Rule.Name != "GoPro → Immich" {
		t.Errorf("first match should win, got %s", result.Rule.Name)
	}
}

func TestMatcher_ANDWithinEntry(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	// Make matches but Model doesn't → no match (AND within entry).
	meta := map[string]string{
		"Make":  "GoPro",
		"Model": "HERO12 Black",
	}

	result := m.Match(meta, "immich")
	if result.Matched {
		t.Error("expected no match when Model differs (AND within entry)")
	}
}

func TestMatcher_ORBetweenEntries(t *testing.T) {
	cfg := testConfig()
	// Add a rule with two match entries (OR).
	cfg.Rules = append(cfg.Rules, config.Rule{
		Name: "Multi-camera rule",
		Match: []config.MatchEntry{
			{"Make": "Canon"},
			{"Make": "Sony"},
		},
		Destinations: []string{"immich"},
	})

	m := NewMatcher(cfg)

	// Sony should match via second entry.
	result := m.Match(map[string]string{"Make": "Sony"}, "immich")
	if !result.Matched || result.Rule.Name != "Multi-camera rule" {
		t.Error("expected Sony to match via OR between entries")
	}
}

func TestMatcher_NumericThreshold(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	tests := []struct {
		iso      string
		expected bool
	}{
		{"800", true},   // inclusive threshold
		{"1600", true},  // above
		{"400", false},  // below
		{"abc", false},  // non-numeric
	}

	for _, tt := range tests {
		meta := map[string]string{
			"Make":  "GoPro",
			"Model": "HERO13 Black",
			"ISO":   tt.iso,
		}
		result := m.Match(meta, "immich")
		if result.Params.ApplyDenoise != tt.expected {
			t.Errorf("ISO %s: expected denoise=%v, got %v", tt.iso, tt.expected, result.Params.ApplyDenoise)
		}
	}
}

func TestMatcher_MissingField(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	// Missing ISO → denoise condition is false.
	meta := map[string]string{
		"Make":  "GoPro",
		"Model": "HERO13 Black",
	}
	result := m.Match(meta, "immich")
	if result.Params.ApplyDenoise {
		t.Error("missing ISO should not trigger denoise")
	}
}

func TestMatcher_RuleOverrides(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	meta := map[string]string{"Make": "DJI"}
	result := m.Match(meta, "immich")

	if !result.Matched {
		t.Fatal("expected DJI to match")
	}
	// DJI rule overrides KeepFramerate to false.
	if result.Params.KeepFramerate {
		t.Error("expected KeepFramerate=false from rule override")
	}
	// Other params inherit from default.
	if result.Params.Codec != "hevc" {
		t.Errorf("expected codec=hevc from default, got %s", result.Params.Codec)
	}
}

func TestMatcher_CaseInsensitive(t *testing.T) {
	cfg := testConfig()
	m := NewMatcher(cfg)

	meta := map[string]string{
		"Make":  "gopro", // lowercase
		"Model": "hero13 black", // lowercase
	}
	result := m.Match(meta, "immich")
	if !result.Matched {
		t.Error("expected case-insensitive match")
	}
}

func TestShouldTranscode_OnlyMatched(t *testing.T) {
	cfg := testConfig()
	trueVal := true
	cfg.Settings.TranscodeOnlyMatched = &trueVal
	m := NewMatcher(cfg)

	result := MatchResult{Matched: false}
	ok, reason := m.ShouldTranscode(result, "immich")
	if ok {
		t.Error("expected skip when transcode_only_matched=true and no match")
	}
	if reason == "" {
		t.Error("expected skip reason")
	}
}

func TestShouldTranscode_DefaultFallback(t *testing.T) {
	cfg := testConfig()
	falseVal := false
	cfg.Settings.TranscodeOnlyMatched = &falseVal
	m := NewMatcher(cfg)

	result := MatchResult{Matched: false}
	ok, _ := m.ShouldTranscode(result, "immich")
	if !ok {
		t.Error("expected transcode when transcode_only_matched=false and default lists dest")
	}
}

func TestShouldTranscode_DefaultNotListingDest(t *testing.T) {
	cfg := testConfig()
	falseVal := false
	cfg.Settings.TranscodeOnlyMatched = &falseVal
	cfg.Default.Destinations = []string{"immich"} // resolve not listed
	m := NewMatcher(cfg)

	result := MatchResult{Matched: false}
	ok, _ := m.ShouldTranscode(result, "resolve")
	if ok {
		t.Error("expected skip when default doesn't list destination")
	}
}

func TestMatchPattern(t *testing.T) {
	tests := []struct {
		value   string
		pattern string
		want    bool
	}{
		{"GPLOG2", "GPLOG2", true},
		{"gplog2", "GPLOG2", true},
		{"GP-Log", "GPLOG2", false},
		{"800", "800+", true},
		{"1600", "800+", true},
		{"400", "800+", false},
		{"800", "800-", true},
		{"400", "800-", true},
		{"1600", "800-", false},
		{"abc", "800+", false},
	}
	for _, tt := range tests {
		got := matchPattern(tt.value, tt.pattern)
		if got != tt.want {
			t.Errorf("matchPattern(%q, %q) = %v, want %v", tt.value, tt.pattern, got, tt.want)
		}
	}
}
