// Package config loads and validates the moulinette YAML configuration.
//
// The schema is defined by moulinette.yaml.example and ADR 0008. Match and
// filter conditions use generic exiftool field names — no hardcoded fields.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"gopkg.in/yaml.v3"
)

// Config is the root of the YAML configuration.
type Config struct {
	Source       Source        `yaml:"source"`
	Settings     Settings      `yaml:"settings"`
	Destinations []Destination `yaml:"destination_libraries"`
	Default      Default       `yaml:"default"`
	Rules        []Rule        `yaml:"rules"`

	// baseDir is the directory containing the config file. Relative paths
	// (LUT files, relative source/dest paths) resolve against it.
	// Set by Load; not deserialized from YAML.
	baseDir string
}

// Source is the read-only source library.
type Source struct {
	Path string `yaml:"path"`
}

// Settings holds global runtime parameters.
type Settings struct {
	MaxConcurrentTranscodes int    `yaml:"max_concurrent_transcodes"`
	MaxCPUCores             int    `yaml:"max_cpu_cores"`
	MaxMemoryMB             int    `yaml:"max_memory_mb"`
	WebBind                 string `yaml:"web_bind"`
	WebPort                 int    `yaml:"web_port"`
	MassDeleteThreshold     int    `yaml:"mass_delete_threshold"`
	ScanTimeoutSeconds      int    `yaml:"scan_timeout_seconds"`
	WriteTimeoutSeconds     int    `yaml:"write_timeout_seconds"`
	// HardwareAccel enables GPU-accelerated encoding.
	// Values: "" (CPU only), "auto" (detect), "nvenc", "vaapi", "videotoolbox", "qsv".
	HardwareAccel string `yaml:"hardware_accel"`
	// TranscodeOnlyMatched defaults to true when unset. Pointer to
	// distinguish "unset" from explicit false.
	TranscodeOnlyMatched *bool `yaml:"transcode_only_matched"`
}

// OnlyMatched returns the effective transcode_only_matched value (default true).
func (s Settings) OnlyMatched() bool {
	if s.TranscodeOnlyMatched == nil {
		return true
	}
	return *s.TranscodeOnlyMatched
}

// Destination is a named target library.
type Destination struct {
	Name      string `yaml:"name"`
	Path      string `yaml:"path"`
	Type      string `yaml:"type"`      // "normal" or "sshfs"
	Container string `yaml:"container"` // output container, e.g. "mp4"
}

// TranscodeParams are the ffmpeg encoding parameters.
type TranscodeParams struct {
	Codec      string `yaml:"codec"`
	Resolution string `yaml:"resolution"`
	CRF        int    `yaml:"crf"`
	Audio      string `yaml:"audio"`
}

// Default is the base configuration inherited by all rules.
type Default struct {
	KeepFramerate   bool            `yaml:"keep_framerate"`
	KeepAspectRatio bool            `yaml:"keep_aspect_ratio"`
	KeepTimecode    bool            `yaml:"keep_timecode"`
	Container       string          `yaml:"container"`
	Transcode       TranscodeParams `yaml:"transcode"`
	Destinations    []string        `yaml:"destinations"`
}

// Rule matches source files by exiftool metadata and applies filters on top
// of the default transcode params. Evaluated per-destination, first match wins.
type Rule struct {
	Name         string       `yaml:"name"`
	Match        []MatchEntry `yaml:"match"`
	Filter       *Filter      `yaml:"filter"`
	Destinations []string     `yaml:"destinations"`

	// Optional overrides. Unset fields inherit from Default.
	// Pointers distinguish "unset" from explicit false/zero.
	KeepFramerate   *bool            `yaml:"keep_framerate"`
	KeepAspectRatio *bool            `yaml:"keep_aspect_ratio"`
	KeepTimecode    *bool            `yaml:"keep_timecode"`
	Container       string           `yaml:"container"`
	Transcode       *TranscodeParams `yaml:"transcode"`
}

// MatchEntry is one AND-group of exiftool field conditions.
// Keys are exiftool field names (e.g. "Make", "Model", "ISO").
// Values are match patterns: exact string (case-insensitive) or numeric
// comparison with suffix — "800+" means >= 800, "800-" means <= 800.
// Entries within a rule's match list are OR'd together.
type MatchEntry map[string]string

// UnmarshalYAML decodes a match entry, accepting scalar values of any YAML
// type and normalizing them to their string representation.
func (m *MatchEntry) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("match entry must be a mapping of field: value, got %s", nodeKind(node))
	}
	entry := make(MatchEntry, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		valNode := node.Content[i+1]
		var val string
		if err := valNode.Decode(&val); err != nil {
			// Value is not a plain string (e.g. int, bool) — stringify it.
			var iface interface{}
			if derr := valNode.Decode(&iface); derr != nil {
				return fmt.Errorf("match field %q: cannot decode value: %w", key, derr)
			}
			val = fmt.Sprintf("%v", iface)
		}
		entry[key] = val
	}
	*m = entry
	return nil
}

// Filter is a set of conditional actions within a rule.
type Filter struct {
	Match []FilterEntry `yaml:"match"`
}

// Known filter action keys. Everything else in a filter entry is treated
// as an exiftool field condition (ADR 0008).
var filterActionKeys = map[string]bool{
	"apply_lut":             true,
	"apply_noise_reduction": true,
}

// FilterEntry is one AND-group of filter conditions plus their actions.
// Condition keys are exiftool field names; action keys come from a known
// list (apply_lut, apply_noise_reduction).
type FilterEntry struct {
	// Conditions maps exiftool field name → match pattern.
	Conditions map[string]string
	// ApplyLUT is the LUT file path to apply when conditions match.
	// Empty means no LUT action in this entry.
	ApplyLUT string
	// ApplyNoiseReduction enables denoise when conditions match.
	ApplyNoiseReduction bool
}

// UnmarshalYAML splits a filter entry into condition fields and action keys.
func (f *FilterEntry) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("filter entry must be a mapping, got %s", nodeKind(node))
	}
	entry := FilterEntry{Conditions: make(map[string]string)}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		valNode := node.Content[i+1]

		if filterActionKeys[key] {
			switch key {
			case "apply_lut":
				if err := valNode.Decode(&entry.ApplyLUT); err != nil {
					return fmt.Errorf("apply_lut: %w", err)
				}
			case "apply_noise_reduction":
				if err := valNode.Decode(&entry.ApplyNoiseReduction); err != nil {
					return fmt.Errorf("apply_noise_reduction: %w", err)
				}
			}
			continue
		}

		// Condition field — normalize value to string.
		var val string
		if err := valNode.Decode(&val); err != nil {
			var iface interface{}
			if derr := valNode.Decode(&iface); derr != nil {
				return fmt.Errorf("filter field %q: cannot decode value: %w", key, derr)
			}
			val = fmt.Sprintf("%v", iface)
		}
		entry.Conditions[key] = val
	}
	*f = entry
	return nil
}

// HasActions reports whether this filter entry applies any action.
func (f FilterEntry) HasActions() bool {
	return f.ApplyLUT != "" || f.ApplyNoiseReduction
}

// Load reads and parses the YAML config at path. It does not validate —
// call Validate separately. Relative paths are resolved against the
// config file's directory during validation.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	cfg.baseDir = filepath.Dir(abs)

	return &cfg, nil
}

// BaseDir returns the directory containing the loaded config file.
func (c *Config) BaseDir() string {
	return c.baseDir
}

// ResolvePath resolves a possibly-relative path against the config file's
// directory and returns the cleaned absolute path.
func (c *Config) ResolvePath(p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.baseDir, p)
	}
	return filepath.Clean(p)
}

// DestinationByName returns the destination with the given name, or nil.
func (c *Config) DestinationByName(name string) *Destination {
	for i := range c.Destinations {
		if c.Destinations[i].Name == name {
			return &c.Destinations[i]
		}
	}
	return nil
}

func nodeKind(n *yaml.Node) string {
	switch n.Kind {
	case yaml.DocumentNode:
		return "document"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.MappingNode:
		return "mapping"
	case yaml.ScalarNode:
		return fmt.Sprintf("scalar %q", n.Value)
	case yaml.AliasNode:
		return "alias"
	default:
		return "unknown(" + strconv.Itoa(int(n.Kind)) + ")"
	}
}
