package transcode

import (
	"fmt"
	"strings"

	"github.com/se0wtf/moulinette/internal/sync"
)

// FFmpegBuilder constructs ffmpeg command arguments from resolved params.
type FFmpegBuilder struct {
	binary string
}

// NewFFmpegBuilder returns a builder using the given binary path.
func NewFFmpegBuilder(binary string) *FFmpegBuilder {
	if binary == "" {
		binary = "ffmpeg"
	}
	return &FFmpegBuilder{binary: binary}
}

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
//   - -r: preserve exact frame rate (when keep_framerate)
//   - -c:a copy: audio passthrough
func (b *FFmpegBuilder) BuildArgs(input, output string, params sync.ResolvedParams, probe *ProbeResult) []string {
	var args []string

	args = append(args, "-y") // overwrite output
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
			filters = append(filters, scaleExpr)
		}
	}

	// Ensure compatible pixel format.
	filters = append(filters, "format=yuv420p")

	if len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}

	// Video codec.
	switch params.Codec {
	case "hevc", "h265":
		args = append(args, "-c:v", "libx265")
		args = append(args, "-preset", "medium")
		args = append(args, "-crf", fmt.Sprintf("%d", params.CRF))
		args = append(args, "-tag:v", "hvc1") // Apple compatibility
	case "h264", "avc":
		args = append(args, "-c:v", "libx264")
		args = append(args, "-preset", "medium")
		args = append(args, "-crf", fmt.Sprintf("%d", params.CRF))
	case "prores":
		args = append(args, "-c:v", "prores_ks")
		args = append(args, "-profile:v", "3")
	default:
		args = append(args, "-c:v", "libx265")
		args = append(args, "-crf", fmt.Sprintf("%d", params.CRF))
	}

	// Frame rate preservation.
	if params.KeepFramerate && probe.FrameRate != "" && probe.FrameRate != "0/0" {
		args = append(args, "-r", probe.FrameRate)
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
