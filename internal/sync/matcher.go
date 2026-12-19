package sync

import (
	"strconv"
	"strings"

	"github.com/se0wtf/moulinette/internal/config"
)

// Matcher resolves which rule (if any) applies to a video file for a
// given destination, and computes the final transcode parameters.
//
// Matching model (ADR 0008):
//   - Rules are evaluated per-destination, top to bottom.
//   - The first rule whose match conditions match the video's exiftool
//     metadata AND whose destinations list includes the target wins.
//   - Match fields are generic exiftool field names.
//   - Within one match entry: all fields must match (AND).
//   - Between match entries: any entry matching wins (OR).
type Matcher struct {
	cfg *config.Config
}

// NewMatcher returns a Matcher for the given config.
func NewMatcher(cfg *config.Config) *Matcher {
	return &Matcher{cfg: cfg}
}

// MatchResult is the outcome of matching a video against the rule set
// for one destination.
type MatchResult struct {
	// Matched is true when a rule matched.
	Matched bool
	// Rule is the matched rule, or nil.
	Rule *config.Rule
	// Params is the resolved transcode parameters (default + rule overrides
	// + filter actions).
	Params ResolvedParams
	// AppliedFilters lists the filter actions that fired.
	AppliedFilters []string
}

// Match finds the first rule matching the given metadata for the destination
// and resolves the final transcode parameters.
//
// metadata is a map of exiftool field name → string value, as returned by
// metadata.ExifTool.Extract().
func (m *Matcher) Match(metadata map[string]string, destName string) MatchResult {
	// Start with default params.
	params := m.defaultParams()

	// Find the first matching rule for this destination.
	for i := range m.cfg.Rules {
		rule := &m.cfg.Rules[i]

		// Rule must list this destination.
		if !containsString(rule.Destinations, destName) {
			continue
		}

		// Check if any match entry matches (OR between entries).
		if !m.matchesAnyEntry(rule.Match, metadata) {
			continue
		}

		// Rule matched. Merge overrides onto defaults.
		params = m.mergeRuleParams(params, rule)

		// Apply matching filters.
		applied := m.applyFilters(rule, metadata, &params)

		return MatchResult{
			Matched:        true,
			Rule:           rule,
			Params:         params,
			AppliedFilters: applied,
		}
	}

	// No rule matched.
	return MatchResult{
		Matched: false,
		Params:  params,
	}
}

// defaultParams builds ResolvedParams from the config's default block.
func (m *Matcher) defaultParams() ResolvedParams {
	d := m.cfg.Default
	return ResolvedParams{
		KeepFramerate:   d.KeepFramerate,
		KeepAspectRatio: d.KeepAspectRatio,
		KeepTimecode:    d.KeepTimecode,
		Container:       d.Container,
		Codec:           d.Transcode.Codec,
		Resolution:      d.Transcode.Resolution,
		CRF:             d.Transcode.CRF,
		Audio:           d.Transcode.Audio,
	}
}

// mergeRuleParams applies a rule's explicit overrides onto the defaults.
func (m *Matcher) mergeRuleParams(params ResolvedParams, rule *config.Rule) ResolvedParams {
	if rule.KeepFramerate != nil {
		params.KeepFramerate = *rule.KeepFramerate
	}
	if rule.KeepAspectRatio != nil {
		params.KeepAspectRatio = *rule.KeepAspectRatio
	}
	if rule.KeepTimecode != nil {
		params.KeepTimecode = *rule.KeepTimecode
	}
	if rule.Container != "" {
		params.Container = rule.Container
	}
	if rule.Transcode != nil {
		if rule.Transcode.Codec != "" {
			params.Codec = rule.Transcode.Codec
		}
		if rule.Transcode.Resolution != "" {
			params.Resolution = rule.Transcode.Resolution
		}
		if rule.Transcode.CRF != 0 {
			params.CRF = rule.Transcode.CRF
		}
		if rule.Transcode.Audio != "" {
			params.Audio = rule.Transcode.Audio
		}
	}
	return params
}

// applyFilters evaluates a rule's filter entries against the metadata
// and applies matching actions to params. Returns the list of applied
// action descriptions.
func (m *Matcher) applyFilters(rule *config.Rule, metadata map[string]string, params *ResolvedParams) []string {
	if rule.Filter == nil {
		return nil
	}

	var applied []string
	lutApplied := false

	for _, entry := range rule.Filter.Match {
		if !m.matchesConditions(entry.Conditions, metadata) {
			continue
		}

		if entry.ApplyLUT != "" && !lutApplied {
			params.ApplyLUT = m.cfg.ResolvePath(entry.ApplyLUT)
			applied = append(applied, "lut:"+entry.ApplyLUT)
			lutApplied = true
		}
		if entry.ApplyNoiseReduction {
			params.ApplyDenoise = true
			applied = append(applied, "denoise")
		}
	}

	return applied
}

// matchesAnyEntry checks if any match entry (OR) matches the metadata.
func (m *Matcher) matchesAnyEntry(entries []config.MatchEntry, metadata map[string]string) bool {
	for _, entry := range entries {
		if m.matchesConditions(entry, metadata) {
			return true
		}
	}
	return false
}

// matchesConditions checks if all conditions in a map match (AND).
func (m *Matcher) matchesConditions(conditions map[string]string, metadata map[string]string) bool {
	if len(conditions) == 0 {
		return false
	}
	for field, pattern := range conditions {
		value, ok := metadata[field]
		if !ok {
			// Missing metadata field → condition is false (ADR 0008).
			return false
		}
		if !matchPattern(value, pattern) {
			return false
		}
	}
	return true
}

// matchPattern matches a metadata value against a pattern.
// Patterns:
//   - Exact string (case-insensitive): "GPLOG2" matches "gplog2"
//   - Numeric >= : "800+" matches any value >= 800
//   - Numeric <= : "800-" matches any value <= 800
func matchPattern(value, pattern string) bool {
	// Numeric comparison patterns.
	if strings.HasSuffix(pattern, "+") {
		threshold, err := strconv.ParseFloat(strings.TrimSuffix(pattern, "+"), 64)
		if err == nil {
			v, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return false
			}
			return v >= threshold
		}
	}
	if strings.HasSuffix(pattern, "-") {
		threshold, err := strconv.ParseFloat(strings.TrimSuffix(pattern, "-"), 64)
		if err == nil {
			v, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return false
			}
			return v <= threshold
		}
	}

	// Exact string match, case-insensitive.
	return strings.EqualFold(value, pattern)
}

// ShouldTranscode determines whether a file should be transcoded for a
// destination based on the match result and the transcode_only_matched setting.
func (m *Matcher) ShouldTranscode(result MatchResult, destName string) (bool, string) {
	if result.Matched {
		return true, ""
	}

	// No rule matched. Check transcode_only_matched.
	if m.cfg.Settings.OnlyMatched() {
		return false, "no rule matched and transcode_only_matched is true"
	}

	// Check if the default block lists this destination.
	if !containsString(m.cfg.Default.Destinations, destName) {
		return false, "no rule matched and default does not list this destination"
	}

	return true, ""
}

func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
