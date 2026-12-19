package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// validDestinationTypes are the allowed destination type values.
var validDestinationTypes = map[string]bool{
	"normal": true,
	"sshfs":  true,
}

// Validate checks the config for structural and referential errors.
// It returns a single error describing the first problem found, or a
// joined error listing all problems. Relative paths (LUT files, source,
// destinations) are resolved against the config file's directory.
func (c *Config) Validate() error {
	var errs []string

	errs = append(errs, c.validateSource()...)
	errs = append(errs, c.validateSettings()...)
	errs = append(errs, c.validateDestinations()...)
	errs = append(errs, c.validateDefault()...)
	errs = append(errs, c.validateRules()...)
	errs = append(errs, c.validateNoOverlap()...)

	if len(errs) > 0 {
		return fmt.Errorf("config validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func (c *Config) validateSource() []string {
	var errs []string
	if strings.TrimSpace(c.Source.Path) == "" {
		errs = append(errs, "source.path is required")
	}
	return errs
}

func (c *Config) validateSettings() []string {
	var errs []string
	s := c.Settings
	if s.MaxConcurrentTranscodes < 0 {
		errs = append(errs, "settings.max_concurrent_transcodes must be >= 0")
	}
	if s.WebPort != 0 && (s.WebPort < 1 || s.WebPort > 65535) {
		errs = append(errs, fmt.Sprintf("settings.web_port %d is out of range (1-65535)", s.WebPort))
	}
	if s.MassDeleteThreshold < 0 {
		errs = append(errs, "settings.mass_delete_threshold must be >= 0")
	}
	return errs
}

func (c *Config) validateDestinations() []string {
	var errs []string
	if len(c.Destinations) == 0 {
		errs = append(errs, "at least one destination library is required")
		return errs
	}

	seen := make(map[string]bool, len(c.Destinations))
	for i, d := range c.Destinations {
		label := fmt.Sprintf("destination_libraries[%d]", i)
		if d.Name != "" {
			label = fmt.Sprintf("destination %q", d.Name)
		}

		if strings.TrimSpace(d.Name) == "" {
			errs = append(errs, fmt.Sprintf("%s: name is required", label))
		} else if seen[d.Name] {
			errs = append(errs, fmt.Sprintf("duplicate destination name %q", d.Name))
		} else {
			seen[d.Name] = true
		}

		if strings.TrimSpace(d.Path) == "" {
			errs = append(errs, fmt.Sprintf("%s: path is required", label))
		}
		if !validDestinationTypes[d.Type] {
			errs = append(errs, fmt.Sprintf("%s: invalid type %q (must be \"normal\" or \"sshfs\")", label, d.Type))
		}
		if strings.TrimSpace(d.Container) == "" {
			errs = append(errs, fmt.Sprintf("%s: container is required", label))
		}
	}
	return errs
}

func (c *Config) validateDefault() []string {
	var errs []string
	for _, ref := range c.Default.Destinations {
		if c.DestinationByName(ref) == nil {
			errs = append(errs, fmt.Sprintf("default.destinations references undefined destination %q", ref))
		}
	}
	return errs
}

func (c *Config) validateRules() []string {
	var errs []string
	seen := make(map[string]bool, len(c.Rules))

	for i, r := range c.Rules {
		label := fmt.Sprintf("rules[%d]", i)
		if r.Name != "" {
			label = fmt.Sprintf("rule %q", r.Name)
		}

		if strings.TrimSpace(r.Name) == "" {
			errs = append(errs, fmt.Sprintf("%s: name is required", label))
		} else if seen[r.Name] {
			errs = append(errs, fmt.Sprintf("duplicate rule name %q", r.Name))
		} else {
			seen[r.Name] = true
		}

		if len(r.Match) == 0 {
			errs = append(errs, fmt.Sprintf("%s: at least one match entry is required", label))
		}
		for j, m := range r.Match {
			if len(m) == 0 {
				errs = append(errs, fmt.Sprintf("%s: match entry %d is empty", label, j))
			}
		}

		for _, ref := range r.Destinations {
			if c.DestinationByName(ref) == nil {
				errs = append(errs, fmt.Sprintf("%s: destinations references undefined destination %q", label, ref))
			}
		}

		if r.Filter != nil {
			errs = append(errs, c.validateFilter(label, r.Filter)...)
		}
	}
	return errs
}

func (c *Config) validateFilter(ruleLabel string, f *Filter) []string {
	var errs []string
	for j, entry := range f.Match {
		if len(entry.Conditions) == 0 {
			errs = append(errs, fmt.Sprintf("%s: filter entry %d has no conditions", ruleLabel, j))
		}
		if !entry.HasActions() {
			errs = append(errs, fmt.Sprintf("%s: filter entry %d has no action (apply_lut / apply_noise_reduction)", ruleLabel, j))
		}
		if entry.ApplyLUT != "" {
			lutPath := c.ResolvePath(entry.ApplyLUT)
			if _, err := os.Stat(lutPath); err != nil {
				errs = append(errs, fmt.Sprintf("%s: filter entry %d: LUT file %q not found (resolved to %s)", ruleLabel, j, entry.ApplyLUT, lutPath))
			}
		}
	}
	return errs
}

// validateNoOverlap rejects configurations where the source path and any
// destination path (or two destination paths) contain one another. Overlapping
// roots risk recursive scans and destructive deletes (ADR 0006).
func (c *Config) validateNoOverlap() []string {
	var errs []string

	type namedPath struct {
		label    string
		path     string
		resolved string
	}
	paths := []namedPath{}
	if strings.TrimSpace(c.Source.Path) != "" {
		path := c.ResolvePath(c.Source.Path)
		paths = append(paths, namedPath{"source", path, resolveSymlinks(path)})
	}
	for _, d := range c.Destinations {
		if strings.TrimSpace(d.Path) != "" && d.Name != "" {
			path := c.ResolvePath(d.Path)
			paths = append(paths, namedPath{fmt.Sprintf("destination %q", d.Name), path, resolveSymlinks(path)})
		}
	}

	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			a, b := paths[i], paths[j]
			if pathsOverlap(a.path, b.path) {
				errs = append(errs, fmt.Sprintf("overlapping paths: %s (%s) and %s (%s)", a.label, a.path, b.label, b.path))
				continue
			}
			if pathsOverlap(a.resolved, b.resolved) {
				errs = append(errs, fmt.Sprintf("overlapping paths after resolving symlinks: %s (%s -> %s) and %s (%s -> %s)", a.label, a.path, a.resolved, b.label, b.path, b.resolved))
			}
		}
	}
	return errs
}

// resolveSymlinks returns the canonical form of an existing path. Paths that
// do not exist yet retain their lexical form so startup validation still
// catches configured overlaps before directories are created.
func resolveSymlinks(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

// pathsOverlap reports whether one cleaned absolute path is equal to or
// contained within the other.
func pathsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	return isPrefixPath(a, b) || isPrefixPath(b, a)
}

// isPrefixPath reports whether parent is equal to or an ancestor of child.
// Both must be cleaned absolute paths.
func isPrefixPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	// rel == "." means equal; a rel that doesn't start with ".." means child
	// is inside parent.
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." && !filepath.IsAbs(rel))
}
