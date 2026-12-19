// Package metadata extracts video metadata via the ExifTool subprocess.
//
// ExifTool 13.05+ is required for DJI djmd protobuf decoding (ADR 0003).
// Log profile detection has three states — known, unknown, extraction
// failure — and unknown/failure blocks transcoding. It never silently
// falls back to Rec.709.
package metadata

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// MinExifToolVersion is the minimum exiftool version required for DJI
// djmd protobuf decoding (ADR 0003).
const MinExifToolVersion = "13.05"

// ExifTool wraps the exiftool subprocess.
type ExifTool struct {
	binary string
}

// NewExifTool returns an ExifTool using the given binary path.
// An empty binary looks up "exiftool" in PATH.
func NewExifTool(binary string) *ExifTool {
	if binary == "" {
		binary = "exiftool"
	}
	return &ExifTool{binary: binary}
}

// Version runs "exiftool -ver" and returns the version string (e.g. "13.69").
func (e *ExifTool) Version() (string, error) {
	out, err := exec.Command(e.binary, "-ver").Output()
	if err != nil {
		return "", fmt.Errorf("exiftool -ver: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("exiftool -ver: empty version string")
	}
	return v, nil
}

// CheckVersion verifies the installed exiftool meets the minimum required
// version. Returns an error describing the shortfall if not.
func (e *ExifTool) CheckVersion() error {
	v, err := e.Version()
	if err != nil {
		return err
	}
	if !versionGTE(v, MinExifToolVersion) {
		return fmt.Errorf("exiftool %s is too old: need >= %s for DJI djmd support", v, MinExifToolVersion)
	}
	return nil
}

// Extract reads the requested exiftool fields from the file at path.
// Fields are exiftool tag names (e.g. "Make", "Model", "ColorMode").
// Returns a map of field name → string value. Fields absent from the file
// are absent from the map. Values use exiftool's print conversion
// (human-readable form), matching what the survey script reports.
func (e *ExifTool) Extract(path string, fields []string) (map[string]string, error) {
	if len(fields) == 0 {
		return nil, fmt.Errorf("exiftool extract: no fields requested")
	}

	// -j emits a JSON array with one object per input file. Requesting
	// specific tags keeps the payload small and the parse unambiguous:
	// missing fields are simply absent from the object.
	args := make([]string, 0, len(fields)+2)
	args = append(args, "-j")
	for _, f := range fields {
		args = append(args, "-"+f)
	}
	args = append(args, path)

	out, err := exec.Command(e.binary, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("exiftool extract %s: %w", path, err)
	}

	var results []map[string]interface{}
	if err := json.Unmarshal(out, &results); err != nil {
		return nil, fmt.Errorf("exiftool extract %s: invalid JSON: %w", path, err)
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("exiftool extract %s: no result", path)
	}

	meta := make(map[string]string, len(results[0]))
	for k, v := range results[0] {
		if k == "SourceFile" {
			continue
		}
		meta[k] = stringify(v)
	}
	return meta, nil
}

// stringify converts a JSON-decoded exiftool value to its string form.
// ExifTool emits strings for print-converted values but bare numbers for
// some numeric tags.
func stringify(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		// JSON numbers decode as float64. Render integers without a
		// decimal point so "800" doesn't become "800.0".
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}

// versionGTE reports whether version a is >= b. Versions are dotted
// numeric strings compared element-wise (e.g. "13.5" >= "13.05").
func versionGTE(a, b string) bool {
	pa := parseVersion(a)
	pb := parseVersion(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func parseVersion(v string) []int {
	parts := strings.Split(strings.TrimSpace(v), ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		// Strip any non-numeric suffix (e.g. "13.69" is clean, but be safe).
		n := 0
		for _, r := range p {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		out = append(out, n)
	}
	return out
}
