package transcode

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/se0wtf/moulinette/internal/sync"
)

// FFmpegBuilder constructs ffmpeg command arguments from resolved params.
type FFmpegBuilder struct {
	binary      string
	hwAccel     string
	hwEncoderH264 string
	hwEncoderH265 string
}

// NewFFmpegBuilder returns a builder using the given binary path.
// hwAccel can be "", "auto", "nvenc", "vaapi", "videotoolbox", or "qsv".
func NewFFmpegBuilder(binary, hwAccel string) *FFmpegBuilder {
	if binary == "" {
		binary = "ffmpeg"
	}
	b := &FFmpegBuilder{binary: binary, hwAccel: hwAccel}
	if hwAccel == "auto" {
		b.hwAccel = detectHardwareAccel(binary)
	}
	b.selectEncoders()
	return b
}

// detectHardwareAccel probes actual hardware by attempting a minimal encode
// with each backend. Compiled-in encoders don't mean the hardware is present —
// this runs a real 1-frame encode to verify.
func detectHardwareAccel(binary string) string {
	probes := []struct {
		name string
		args []string
	}{
		{"nvenc", []string{
			"-init_hw_device", "cuda",
			"-f", "lavfi", "-i", "testsrc=duration=0.1:size=128x128:rate=1",
			"-c:v", "h264_nvenc", "-f", "null", "-",
		}},
		{"videotoolbox", []string{
			"-f", "lavfi", "-i", "testsrc=duration=0.1:size=128x128:rate=1",
			"-c:v", "h264_videotoolbox", "-f", "null", "-",
		}},
		{"vaapi", []string{
			"-vaapi_device", "/dev/dri/renderD128",
			"-f", "lavfi", "-i", "testsrc=duration=0.1:size=128x128:rate=1",
			"-vf", "format=nv12,hwupload",
			"-c:v", "h264_vaapi", "-f", "null", "-",
		}},
		{"qsv", []string{
			"-f", "lavfi", "-i", "testsrc=duration=0.1:size=128x128:rate=1",
			"-c:v", "h264_qsv", "-f", "null", "-",
		}},
	}

	for _, probe := range probes {
		cmd := exec.Command(binary, append([]string{"-hide_banner", "-loglevel", "error"}, probe.args...)...)
		if err := cmd.Run(); err == nil {
			return probe.name
		}
	}
	return ""
}

// selectEncoders picks the best encoder names for the configured hwAccel.
func (b *FFmpegBuilder) selectEncoders() {
	switch b.hwAccel {
	case "nvenc":
		b.hwEncoderH264 = "h264_nvenc"
		b.hwEncoderH265 = "hevc_nvenc"
	case "vaapi":
		b.hwEncoderH264 = "h264_vaapi"
		b.hwEncoderH265 = "hevc_vaapi"
	case "videotoolbox":
		b.hwEncoderH264 = "h264_videotoolbox"
		b.hwEncoderH265 = "hevc_videotoolbox"
	case "qsv":
		b.hwEncoderH264 = "h264_qsv"
		b.hwEncoderH265 = "hevc_qsv"
	}
}

// HardwareAccel returns the active hardware acceleration mode.
func (b *FFmpegBuilder) HardwareAccel() string {
	return b.hwAccel
}

// maxPreservedFrameRate is the highest frame rate we pass via -r.
// Above this, we let ffmpeg preserve timing naturally — some encoders
// (notably libx265) reject extreme rates like 480fps.
const maxPreservedFrameRate = 120.0

// BuildArgs constructs the full ffmpeg argument list for a transcode job.
//
// The filter graph is built from the resolved params:
//   - LUT: lut3d filter for .cube files
//   - Denoise: hqdn3d filter
//   - Scale: scale filter for resolution target
//   - Format: yuv420p for compatibility
//
// Metadata preservation:
//   - -map_metadata 0: copy all global metadata
//   - -timecode: preserve source timecode (when keep_timecode)
//   - frame rate: preserved via -r for sane rates, natural passthrough above 120fps
//   - -c:a copy: audio passthrough
func (b *FFmpegBuilder) BuildArgs(input, output string, params sync.ResolvedParams, probe *ProbeResult) []string {
	var args []string

	args = append(args, "-y") // overwrite output

	// Hardware acceleration: input-side decode + output-side encode.
	if b.hwAccel == "vaapi" {
		args = append(args, "-vaapi_device", "/dev/dri/renderD128")
	}

	args = append(args, "-i", input)

	// Map first video stream and first audio stream (if present).
	// Don't use -map 0 — it includes data streams (timecode track, GPMF)
	// that can't be copied to MP4 and cause "no packets" errors.
	// Timecode is preserved via -timecode flag instead.
	args = append(args, "-map", "0:v:0")
	args = append(args, "-map", "0:a:0?")

	// Copy global metadata.
	args = append(args, "-map_metadata", "0")

	// Video filter chain.
	var filters []string

	// VAAPI requires upload to GPU surfaces before filtering.
	if b.hwAccel == "vaapi" {
		filters = append(filters, "format=nv12,hwupload")
	}

	// LUT filter (must come before scale for correct color space handling).
	if params.ApplyLUT != "" {
		filters = append(filters, fmt.Sprintf("lut3d=file='%s'", escapeFilterPath(params.ApplyLUT)))
	}

	// Denoise filter.
	if params.ApplyDenoise {
		filters = append(filters, "hqdn3d=4:3:6:4.5")
	}

	// Scale filter.
	if params.Resolution != "" {
		scaleExpr := scaleExpression(params.Resolution, probe)
		if scaleExpr != "" {
			if b.hwAccel == "vaapi" {
				// VAAPI scale operates on GPU surfaces.
				scaleExpr = strings.Replace(scaleExpr, "scale=", "scale_vaapi=", 1)
			}
			filters = append(filters, scaleExpr)
		}
	}

	// Ensure compatible pixel format.
	if b.hwAccel == "vaapi" {
		filters = append(filters, "format=nv12")
	} else {
		filters = append(filters, "format=yuv420p")
	}

	if len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}

	// Video codec — hardware or software encoder.
	args = b.appendVideoCodec(args, params)

	// Frame rate preservation.
	// Only force -r for sane rates; extreme rates (240/480/960fps slow-mo)
	// are preserved naturally by ffmpeg's default passthrough. Forcing
	// -r 480/1 causes libx265 to fail with obscure exit codes.
	if params.KeepFramerate && probe.FrameRate != "" && probe.FrameRate != "0/0" {
		if probe.FrameRateFloat > 0 && probe.FrameRateFloat <= maxPreservedFrameRate {
			args = append(args, "-r", probe.FrameRate)
		}
		// Above maxPreservedFrameRate: no -r flag, ffmpeg preserves source timing.
	}

	// Timecode preservation.
	if params.KeepTimecode && probe.Timecode != "" {
		args = append(args, "-timecode", probe.Timecode)
	}

	// Audio: copy as-is (no re-encode).
	if params.Audio == "copy" || params.Audio == "" {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", params.Audio)
	}

	// Output.
	args = append(args, output)

	return args
}

// appendVideoCodec appends codec-specific args to the argument list.
func (b *FFmpegBuilder) appendVideoCodec(args []string, params sync.ResolvedParams) []string {
	codec := strings.ToLower(params.Codec)
	crf := fmt.Sprintf("%d", params.CRF)

	// Hardware encoders take precedence when available for the requested codec.
	if b.hwEncoderH265 != "" && (codec == "hevc" || codec == "h265" || codec == "") {
		switch b.hwAccel {
		case "nvenc":
			args = append(args, "-c:v", b.hwEncoderH265, "-preset", "p5", "-cq", crf, "-tag:v", "hvc1")
		case "vaapi":
			args = append(args, "-c:v", b.hwEncoderH265, "-qp", crf, "-tag:v", "hvc1")
		case "videotoolbox":
			args = append(args, "-c:v", b.hwEncoderH265, "-b:v", "0", "-q:v", crfToVideoToolboxQ(crf), "-tag:v", "hvc1")
		case "qsv":
			args = append(args, "-c:v", b.hwEncoderH265, "-preset", "medium", "-global_quality", crf, "-tag:v", "hvc1")
		}
		return args
	}
	if b.hwEncoderH264 != "" && (codec == "h264" || codec == "avc") {
		switch b.hwAccel {
		case "nvenc":
			args = append(args, "-c:v", b.hwEncoderH264, "-preset", "p5", "-cq", crf)
		case "vaapi":
			args = append(args, "-c:v", b.hwEncoderH264, "-qp", crf)
		case "videotoolbox":
			args = append(args, "-c:v", b.hwEncoderH264, "-b:v", "0", "-q:v", crfToVideoToolboxQ(crf))
		case "qsv":
			args = append(args, "-c:v", b.hwEncoderH264, "-preset", "medium", "-global_quality", crf)
		}
		return args
	}

	// Software encoders.
	switch codec {
	case "hevc", "h265":
		args = append(args, "-c:v", "libx265")
		args = append(args, "-preset", "medium")
		args = append(args, "-crf", crf)
		args = append(args, "-tag:v", "hvc1") // Apple compatibility
	case "h264", "avc":
		args = append(args, "-c:v", "libx264")
		args = append(args, "-preset", "medium")
		args = append(args, "-crf", crf)
	case "prores":
		args = append(args, "-c:v", "prores_ks")
		args = append(args, "-profile:v", "3")
	default:
		args = append(args, "-c:v", "libx265")
		args = append(args, "-crf", crf)
	}
	return args
}

// crfToVideoToolboxQ converts a CRF value (0-51) to VideoToolbox quality (1-100).
// Lower CRF = higher quality; lower q:v = higher quality in VideoToolbox.
// Approximate mapping: CRF 0→100, CRF 51→1.
func crfToVideoToolboxQ(crf string) string {
	var c int
	fmt.Sscanf(crf, "%d", &c)
	q := 100 - (c * 99 / 51)
	if q < 1 {
		q = 1
	}
	return fmt.Sprintf("%d", q)
}

// scaleExpression builds the scale filter expression for a resolution target.
// Returns "" if no scaling is needed.
func scaleExpression(resolution string, probe *ProbeResult) string {
	var targetHeight int
	switch strings.ToLower(resolution) {
	case "1080p", "1080":
		targetHeight = 1080
	case "720p", "720":
		targetHeight = 720
	case "4k", "2160p", "2160":
		targetHeight = 2160
	case "480p", "480":
		targetHeight = 480
	default:
		// Try parsing as a number.
		fmt.Sscanf(resolution, "%d", &targetHeight)
	}

	if targetHeight <= 0 {
		return ""
	}

	// Don't upscale.
	if probe.Height > 0 && probe.Height <= targetHeight {
		return ""
	}

	// Scale preserving aspect ratio. Use -2 for width to ensure divisibility by 2.
	return fmt.Sprintf("scale=-2:%d", targetHeight)
}

// escapeFilterPath escapes special characters in a path for use in an
// ffmpeg filter expression.
func escapeFilterPath(path string) string {
	// Single quotes in filter args need escaping.
	// ffmpeg filter syntax: wrap in single quotes, escape internal quotes as '\''
	return strings.ReplaceAll(path, "'", `'\''`)
}

// Binary returns the ffmpeg binary path.
func (b *FFmpegBuilder) Binary() string {
	return b.binary
}
