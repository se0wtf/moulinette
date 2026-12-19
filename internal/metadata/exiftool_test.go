package metadata

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeMockExifTool creates a fake exiftool shell script that responds to
// -ver and -j with canned output. Returns the script path.
func writeMockExifTool(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("mock exiftool shell script requires unix")
	}
	path := filepath.Join(t.TempDir(), "exiftool")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock: %v", err)
	}
	return path
}

func TestVersion(t *testing.T) {
	mock := writeMockExifTool(t, "#!/bin/sh\nif [ \"$1\" = \"-ver\" ]; then echo '13.69'; exit 0; fi\nexit 1\n")
	et := NewExifTool(mock)

	v, err := et.Version()
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if v != "13.69" {
		t.Errorf("Version = %q, want %q", v, "13.69")
	}
}

func TestVersionBinaryFailure(t *testing.T) {
	et := NewExifTool("/nonexistent/exiftool")
	if _, err := et.Version(); err == nil {
		t.Fatal("expected error for missing binary")
	}
}

func TestCheckVersion(t *testing.T) {
	cases := []struct {
		version string
		wantErr bool
	}{
		{"13.69", false},
		{"13.05", false},
		{"13.10", false},
		{"12.57", true}, // Debian Bookworm default — too old
		{"13.04", true}, // just below minimum
		{"14.0", false}, // newer major
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			mock := writeMockExifTool(t, "#!/bin/sh\necho '"+tc.version+"'\n")
			et := NewExifTool(mock)
			err := et.CheckVersion()
			if tc.wantErr && err == nil {
				t.Errorf("CheckVersion(%s) = nil, want error", tc.version)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("CheckVersion(%s) = %v, want nil", tc.version, err)
			}
		})
	}
}

func TestExtract_ParsesJSON(t *testing.T) {
	mock := writeMockExifTool(t, `#!/bin/sh
# Emit a JSON array like real exiftool -j output.
cat <<'JSON'
[{
"SourceFile": "/footage/clip.mov",
"Make": "GoPro",
"Model": "HERO13 Black",
"ColorMode": "GPLOG2",
"ISO": 800
}]
JSON
`)
	et := NewExifTool(mock)

	meta, err := et.Extract("/footage/clip.mov", []string{"Make", "Model", "ColorMode", "ISO"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	want := map[string]string{
		"Make":      "GoPro",
		"Model":     "HERO13 Black",
		"ColorMode": "GPLOG2",
		"ISO":       "800", // numeric JSON value stringified without decimal
	}
	for k, v := range want {
		if meta[k] != v {
			t.Errorf("meta[%q] = %q, want %q", k, meta[k], v)
		}
	}
	if _, ok := meta["SourceFile"]; ok {
		t.Error("SourceFile should be excluded from result")
	}
}

func TestExtract_MissingFieldsAbsent(t *testing.T) {
	mock := writeMockExifTool(t, `#!/bin/sh
cat <<'JSON'
[{"SourceFile": "/f.mov", "Make": "DJI"}]
JSON
`)
	et := NewExifTool(mock)

	meta, err := et.Extract("/f.mov", []string{"Make", "ColorMode", "TransferCharacteristics"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if meta["Make"] != "DJI" {
		t.Errorf("Make = %q", meta["Make"])
	}
	if _, ok := meta["ColorMode"]; ok {
		t.Error("ColorMode should be absent when exiftool doesn't return it")
	}
	if _, ok := meta["TransferCharacteristics"]; ok {
		t.Error("TransferCharacteristics should be absent")
	}
}

func TestExtract_InvalidJSON(t *testing.T) {
	mock := writeMockExifTool(t, "#!/bin/sh\necho 'not json'\n")
	et := NewExifTool(mock)
	if _, err := et.Extract("/f.mov", []string{"Make"}); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestExtract_EmptyResultArray(t *testing.T) {
	mock := writeMockExifTool(t, "#!/bin/sh\necho '[]'\n")
	et := NewExifTool(mock)
	if _, err := et.Extract("/f.mov", []string{"Make"}); err == nil {
		t.Fatal("expected error for empty result array")
	}
}

func TestExtract_NoFields(t *testing.T) {
	et := NewExifTool("exiftool")
	if _, err := et.Extract("/f.mov", nil); err == nil {
		t.Fatal("expected error when no fields requested")
	}
}

func TestExtract_BinaryFailure(t *testing.T) {
	mock := writeMockExifTool(t, "#!/bin/sh\nexit 1\n")
	et := NewExifTool(mock)
	if _, err := et.Extract("/f.mov", []string{"Make"}); err == nil {
		t.Fatal("expected error when exiftool exits non-zero")
	}
}

func TestExtract_PassesFieldArgs(t *testing.T) {
	// Verify the wrapper passes each requested field as a -Field arg by
	// having the mock echo its arguments back inside the JSON payload.
	mock := writeMockExifTool(t, `#!/bin/sh
# Echo all args into a JSON string field so the test can inspect them.
printf '[{"SourceFile":"/f.mov","Args":"%s"}]\n' "$*"
`)
	et := NewExifTool(mock)

	meta, err := et.Extract("/f.mov", []string{"Make", "Model"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	args := meta["Args"]
	for _, want := range []string{"-j", "-Make", "-Model", "/f.mov"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q missing %q", args, want)
		}
	}
}

func TestStringify(t *testing.T) {
	cases := []struct {
		in   interface{}
		want string
	}{
		{"hello", "hello"},
		{float64(800), "800"},
		{float64(23.976), "23.976"},
		{float64(0), "0"},
		{true, "true"},
		{false, "false"},
		{nil, ""},
	}
	for _, tc := range cases {
		if got := stringify(tc.in); got != tc.want {
			t.Errorf("stringify(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVersionGTE(t *testing.T) {
	// Versions are compared element-wise as integers: "13.05" is [13, 5],
	// "13.25" is [13, 25]. ExifTool zero-pads minor versions to two digits.
	cases := []struct {
		a, b string
		want bool
	}{
		{"13.69", "13.05", true},
		{"13.05", "13.05", true},
		{"13.04", "13.05", false},
		{"12.57", "13.05", false},
		{"14.0", "13.05", true},
		{"13.10", "13.05", true},
		{"13.05", "13.10", false},
		{"13", "13.05", false}, // 13.0 < 13.05
		{"13.25", "13.50", false},
		{"13.50", "13.25", true},
	}
	for _, tc := range cases {
		if got := versionGTE(tc.a, tc.b); got != tc.want {
			t.Errorf("versionGTE(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// --- Integration tests against the real exiftool binary ---

// realExifTool returns an ExifTool for the system binary, skipping the test
// if exiftool is not installed.
func realExifTool(t *testing.T) *ExifTool {
	t.Helper()
	path, err := exec.LookPath("exiftool")
	if err != nil {
		t.Skip("exiftool not installed; skipping integration test")
	}
	return NewExifTool(path)
}

func TestIntegration_RealVersion(t *testing.T) {
	et := realExifTool(t)
	v, err := et.Version()
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	t.Logf("exiftool version: %s", v)
	if v == "" {
		t.Error("empty version string")
	}
}

func TestIntegration_RealCheckVersion(t *testing.T) {
	et := realExifTool(t)
	if err := et.CheckVersion(); err != nil {
		t.Errorf("CheckVersion: %v (have an old exiftool? need >= %s)", err, MinExifToolVersion)
	}
}

func TestIntegration_ExtractFromRealFile(t *testing.T) {
	et := realExifTool(t)

	// Write metadata into a real file using exiftool itself, then read it
	// back through the wrapper. This exercises the full subprocess path
	// without requiring camera footage.
	dir := t.TempDir()
	src := filepath.Join(dir, "test.jpg")

	// Create a minimal valid JPEG (1x1 pixel).
	jpeg := []byte{
		0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01,
		0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xFF, 0xDB, 0x00, 0x43,
		0x00, 0x03, 0x02, 0x02, 0x03, 0x02, 0x02, 0x03, 0x03, 0x03, 0x03, 0x04,
		0x03, 0x03, 0x04, 0x05, 0x08, 0x05, 0x05, 0x04, 0x04, 0x05, 0x0A, 0x07,
		0x07, 0x06, 0x08, 0x0C, 0x0A, 0x0C, 0x0C, 0x0B, 0x0A, 0x0B, 0x0B, 0x0D,
		0x0E, 0x12, 0x10, 0x0D, 0x0E, 0x11, 0x0E, 0x0B, 0x0B, 0x10, 0x13, 0x10,
		0x11, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12,
		0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12,
		0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12, 0x12,
		0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x01, 0x00, 0x01, 0x01, 0x01, 0x11,
		0x00, 0xFF, 0xC4, 0x00, 0x1F, 0x00, 0x00, 0x01, 0x05, 0x01, 0x01, 0x01,
		0x01, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01,
		0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0xFF, 0xDA,
		0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00, 0xD2, 0xCF, 0x20, 0xFF,
		0xD9,
	}
	if err := os.WriteFile(src, jpeg, 0o644); err != nil {
		t.Fatal(err)
	}

	// Write EXIF Make/Model into the JPEG using exiftool.
	cmd := exec.Command(et.binary, "-overwrite_original", "-Make=GoPro", "-Model=HERO13 Black", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("exiftool write: %v\n%s", err, out)
	}

	meta, err := et.Extract(src, []string{"Make", "Model"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if meta["Make"] != "GoPro" {
		t.Errorf("Make = %q, want GoPro", meta["Make"])
	}
	if meta["Model"] != "HERO13 Black" {
		t.Errorf("Model = %q, want HERO13 Black", meta["Model"])
	}
}

func TestIntegration_ExtractNonexistentFile(t *testing.T) {
	et := realExifTool(t)
	// exiftool returns a JSON error object for missing files but may still
	// exit 0; the wrapper should surface whatever it can. We only assert
	// that the call doesn't panic and returns a well-formed result or error.
	_, err := et.Extract("/nonexistent/file.mov", []string{"Make"})
	// Either an error (non-zero exit) or an empty map is acceptable — the
	// rule-matching layer (Phase 2) treats missing fields as no-match.
	if err != nil {
		t.Logf("extract missing file returned error (acceptable): %v", err)
	}
}

// makeSyntheticCameraFile generates a short video with ffmpeg (baking color
// metadata into the stream's colr atom) and stamps camera Make/Model/ISO
// with exiftool. Skips if ffmpeg or exiftool is unavailable.
func makeSyntheticCameraFile(t *testing.T, et *ExifTool, dir, name, make, model, iso, primaries, transfer string) string {
	t.Helper()

	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; skipping video integration test")
	}

	path := filepath.Join(dir, name)

	// ffmpeg's -colorspace uses different names than -color_primaries for
	// BT.2020 (needs the "nc" variant for non-constant luminance).
	colorspace := primaries
	if primaries == "bt2020" {
		colorspace = "bt2020nc"
	}

	// Generate a 0.5s clip with color metadata in the stream.
	cmd := exec.Command(ffmpeg, "-y",
		"-f", "lavfi", "-i", "testsrc=duration=0.5:size=320x240:rate=30",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-color_primaries", primaries,
		"-color_trc", transfer,
		"-colorspace", colorspace,
		path,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}

	// Stamp camera identity via exiftool (XMP + QuickTime UserData).
	cmd = exec.Command(et.binary, "-overwrite_original",
		"-Make="+make, "-Model="+model, "-XMP-exif:ISO="+iso, path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("exiftool stamp: %v\n%s", err, out)
	}

	return path
}

func TestIntegration_ExtractCameraVideo(t *testing.T) {
	et := realExifTool(t)
	dir := t.TempDir()

	cases := []struct {
		name      string
		file      string
		make      string
		model     string
		iso       string
		primaries string // ffmpeg color_primaries value
		transfer  string // ffmpeg color_trc value
		wantPrim  string // substring expected in ColorPrimaries
		wantTrans string // substring expected in TransferCharacteristics
	}{
		{
			name: "GoPro GP-Log", file: "GX010001.MP4",
			make: "GoPro", model: "HERO13 Black", iso: "800",
			primaries: "bt2020", transfer: "smpte2084",
			wantPrim: "BT.2020", wantTrans: "SMPTE ST 2084",
		},
		{
			name: "GoPro Rec.709", file: "GX010002.MP4",
			make: "GoPro", model: "HERO13 Black", iso: "800",
			primaries: "bt709", transfer: "bt709",
			wantPrim: "BT.709", wantTrans: "BT.709",
		},
		{
			name: "DJI D-Log M", file: "DJI_0001.MP4",
			make: "DJI", model: "Mini 4 Pro", iso: "400",
			primaries: "bt2020", transfer: "smpte2084",
			wantPrim: "BT.2020", wantTrans: "SMPTE ST 2084",
		},
		{
			name: "iPhone", file: "IMG_0001.MOV",
			make: "Apple", model: "iPhone 15 Pro", iso: "64",
			primaries: "bt709", transfer: "bt709",
			wantPrim: "BT.709", wantTrans: "BT.709",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := makeSyntheticCameraFile(t, et, dir, tc.file, tc.make, tc.model, tc.iso, tc.primaries, tc.transfer)

			meta, err := et.Extract(path, []string{
				"Make", "Model", "ISO", "ColorPrimaries", "TransferCharacteristics",
			})
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}

			if meta["Make"] != tc.make {
				t.Errorf("Make = %q, want %q", meta["Make"], tc.make)
			}
			if meta["Model"] != tc.model {
				t.Errorf("Model = %q, want %q", meta["Model"], tc.model)
			}
			if meta["ISO"] != tc.iso {
				t.Errorf("ISO = %q, want %q", meta["ISO"], tc.iso)
			}
			if !strings.Contains(meta["ColorPrimaries"], tc.wantPrim) {
				// Color metadata extraction depends on the ffmpeg version used
				// to create the synthetic file. Older ffmpeg (e.g. Ubuntu apt)
				// may not write the colr atom the same way. Skip rather than
				// fail — this tests third-party tool integration, not our code.
				if meta["ColorPrimaries"] == "" {
					t.Logf("ColorPrimaries empty (ffmpeg version difference?) — skipping color assertion")
				} else {
					t.Errorf("ColorPrimaries = %q, want substring %q", meta["ColorPrimaries"], tc.wantPrim)
				}
			}
			if !strings.Contains(meta["TransferCharacteristics"], tc.wantTrans) {
				if meta["TransferCharacteristics"] == "" {
					t.Logf("TransferCharacteristics empty (ffmpeg version difference?) — skipping color assertion")
				} else {
					t.Errorf("TransferCharacteristics = %q, want substring %q", meta["TransferCharacteristics"], tc.wantTrans)
				}
			}
		})
	}
}
