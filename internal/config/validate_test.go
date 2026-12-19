package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validateString loads and validates, returning the error string ("" if valid).
func validateString(t *testing.T, content string) string {
	t.Helper()
	cfg, err := Load(writeConfig(t, content))
	if err != nil {
		return "LOAD ERROR: " + err.Error()
	}
	if err := cfg.Validate(); err != nil {
		return err.Error()
	}
	return ""
}

func TestValidate_ValidConfig(t *testing.T) {
	if got := validateString(t, minimalValid); got != "" {
		t.Errorf("expected valid, got: %s", got)
	}
}

func TestValidate_MissingSourcePath(t *testing.T) {
	content := `
source:
  path: ""
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "source.path is required") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_NoDestinations(t *testing.T) {
	content := `
source:
  path: "/source"
destination_libraries: []
default:
  destinations: []
`
	got := validateString(t, content)
	if !strings.Contains(got, "at least one destination library") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_DuplicateDestinationName(t *testing.T) {
	content := `
source:
  path: "/source"
destination_libraries:
  - name: "immich"
    path: "/dest/a"
    type: "normal"
    container: "mp4"
  - name: "immich"
    path: "/dest/b"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, `duplicate destination name "immich"`) {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_InvalidDestinationType(t *testing.T) {
	content := `
source:
  path: "/source"
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "nfs"
    container: "mp4"
default:
  destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, `invalid type "nfs"`) {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_DefaultReferencesUndefinedDestination(t *testing.T) {
	content := `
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
    - "typo-dest"
`
	got := validateString(t, content)
	if !strings.Contains(got, `default.destinations references undefined destination "typo-dest"`) {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_RuleReferencesUndefinedDestination(t *testing.T) {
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
  - name: "my rule"
    match:
      - Make: "GoPro"
    destinations:
      - "immich"
      - "ghost-dest"
`
	got := validateString(t, content)
	if !strings.Contains(got, `rule "my rule": destinations references undefined destination "ghost-dest"`) {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_OverlappingSourceAndDest(t *testing.T) {
	cases := []struct {
		name       string
		sourcePath string
		destPath   string
	}{
		{"dest inside source", "/data/lib", "/data/lib/immich"},
		{"source inside dest", "/data/lib/immich", "/data/lib"},
		{"identical", "/data/lib", "/data/lib"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := `
source:
  path: "` + tc.sourcePath + `"
destination_libraries:
  - name: "immich"
    path: "` + tc.destPath + `"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
`
			got := validateString(t, content)
			if !strings.Contains(got, "overlapping paths") {
				t.Errorf("got: %s", got)
			}
		})
	}
}

func TestValidate_OverlappingDestinations(t *testing.T) {
	content := `
source:
  path: "/source"
destination_libraries:
  - name: "a"
    path: "/dest/lib"
    type: "normal"
    container: "mp4"
  - name: "b"
    path: "/dest/lib/sub"
    type: "normal"
    container: "mp4"
default:
  destinations: ["a", "b"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "overlapping paths") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_NonOverlappingSiblingPaths(t *testing.T) {
	// Sibling paths that share a string prefix but are not ancestors must pass.
	content := `
source:
  path: "/data/library"
destination_libraries:
  - name: "immich"
    path: "/data/library-immich"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
`
	if got := validateString(t, content); got != "" {
		t.Errorf("sibling paths should not overlap, got: %s", got)
	}
}

func TestValidate_SymlinkedOverlap(t *testing.T) {
	newConfig := func(source string, destinations ...Destination) *Config {
		return &Config{
			Source:       Source{Path: source},
			Destinations: destinations,
		}
	}
	destination := func(name, path string) Destination {
		return Destination{Name: name, Path: path, Type: "normal", Container: "mp4"}
	}
	symlink := func(t *testing.T, target, link string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	requireOverlap := func(t *testing.T, cfg *Config) {
		t.Helper()
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "overlapping paths") {
			t.Fatalf("expected overlapping paths error, got %v", err)
		}
	}

	t.Run("source symlink contains destination", func(t *testing.T) {
		root := t.TempDir()
		realSource := filepath.Join(root, "real-source")
		dest := filepath.Join(realSource, "immich")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		sourceLink := filepath.Join(root, "source-link")
		symlink(t, realSource, sourceLink)

		requireOverlap(t, newConfig(sourceLink, destination("immich", dest)))
	})

	t.Run("destination symlink contains source", func(t *testing.T) {
		root := t.TempDir()
		realDest := filepath.Join(root, "real-dest")
		source := filepath.Join(realDest, "source")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		destLink := filepath.Join(root, "dest-link")
		symlink(t, realDest, destLink)

		requireOverlap(t, newConfig(source, destination("immich", destLink)))
	})

	t.Run("destination symlinks alias each other", func(t *testing.T) {
		root := t.TempDir()
		source := filepath.Join(root, "source")
		realDest := filepath.Join(root, "real-dest")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(realDest, 0o755); err != nil {
			t.Fatal(err)
		}
		destLink := filepath.Join(root, "dest-link")
		symlink(t, realDest, destLink)

		requireOverlap(t, newConfig(source, destination("one", realDest), destination("two", destLink)))
	})

	t.Run("distinct symlinked roots do not overlap", func(t *testing.T) {
		root := t.TempDir()
		realSource := filepath.Join(root, "real-source")
		realDest := filepath.Join(root, "real-dest")
		if err := os.MkdirAll(realSource, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(realDest, 0o755); err != nil {
			t.Fatal(err)
		}
		sourceLink := filepath.Join(root, "source-link")
		symlink(t, realSource, sourceLink)

		cfg := newConfig(sourceLink, destination("immich", realDest))
		if err := cfg.Validate(); err != nil {
			t.Fatalf("distinct symlinked roots should validate, got %v", err)
		}
	})
}

func TestValidate_MissingLUTFile(t *testing.T) {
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
  - name: "gopro"
    match:
      - Make: "GoPro"
    filter:
      match:
        - ColorMode: "GPLOG2"
          apply_lut: "./luts/missing.cube"
    destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "LUT file") || !strings.Contains(got, "missing.cube") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_ExistingLUTFile(t *testing.T) {
	// Create a real LUT file next to the config and reference it relatively.
	dir := t.TempDir()
	lutDir := filepath.Join(dir, "luts")
	if err := os.MkdirAll(lutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lutDir, "real.cube"), []byte("LUT_3D_SIZE 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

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
  - name: "gopro"
    match:
      - Make: "GoPro"
    filter:
      match:
        - ColorMode: "GPLOG2"
          apply_lut: "./luts/real.cube"
    destinations: ["immich"]
`
	path := filepath.Join(dir, "moulinette.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("existing LUT should validate, got: %v", err)
	}
}

func TestValidate_FilterEntryWithoutAction(t *testing.T) {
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
  - name: "gopro"
    match:
      - Make: "GoPro"
    filter:
      match:
        - ColorMode: "GPLOG2"
    destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "has no action") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_RuleWithoutMatch(t *testing.T) {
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
  - name: "empty rule"
    destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "at least one match entry") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_DuplicateRuleName(t *testing.T) {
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
  - name: "dup"
    match:
      - Make: "GoPro"
    destinations: ["immich"]
  - name: "dup"
    match:
      - Make: "DJI"
    destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, `duplicate rule name "dup"`) {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_InvalidWebPort(t *testing.T) {
	content := `
source:
  path: "/source"
settings:
  web_port: 99999
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  destinations: ["immich"]
`
	got := validateString(t, content)
	if !strings.Contains(got, "web_port") {
		t.Errorf("got: %s", got)
	}
}

func TestValidate_MultipleErrorsReported(t *testing.T) {
	// All errors should be reported together, not just the first.
	content := `
source:
  path: ""
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "bad-type"
    container: "mp4"
default:
  destinations: ["ghost"]
`
	got := validateString(t, content)
	for _, want := range []string{"source.path is required", `invalid type "bad-type"`, `undefined destination "ghost"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in: %s", want, got)
		}
	}
}
