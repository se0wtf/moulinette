// Package transcode executes sync plans: ffprobe metadata extraction,
// ffmpeg command construction, atomic writes, and concurrent execution.
//
// Design decisions realized here:
//   ADR 0003 — log profile detection feeds rule matching
//   ADR 0006 — atomic sibling temp writes, failed transcode preserves existing output
package transcode

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// ProbeResult contains the media properties extracted by ffprobe.
type ProbeResult struct {
	// FrameRate is the exact frame rate as a string (e.g. "24000/1001" for 23.976).
	FrameRate string
	// FrameRateFloat is the decimal approximation (e.g. 23.976).
	FrameRateFloat float64
	// Timecode is the starting timecode (e.g. "01:00:00:00"), empty if absent.
	Timecode string
	// Width is the video width in pixels.
	Width int
	// Height is the video height in pixels.
	Height int
	// Duration in seconds.
	Duration float64
	// HasVideo is true when a video stream exists.
	HasVideo bool
	// HasAudio is true when an audio stream exists.
	HasAudio bool
	// AudioCodec is the audio codec name (e.g. "aac", "pcm_s16le").
	AudioCodec string
}

// Prober wraps the ffprobe subprocess.
type Prober struct {
	binary string
}

// NewProber returns a Prober using the given binary path.
// An empty binary looks up "ffprobe" in PATH.
func NewProber(binary string) *Prober {
	if binary == "" {
		binary = "ffprobe"
	}
	return &Prober{binary: binary}
}

// Probe extracts media properties from the file at path.
func (p *Prober) Probe(path string) (*ProbeResult, error) {
	// ffprobe JSON output: streams + format.
	out, err := exec.Command(p.binary,
		"-v", "quiet",
		"-print_format", "json",
		"-show_streams",
		"-show_format",
		path,
	).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", path, err)
	}

	var data struct {
		Streams []struct {
			CodecType    string `json:"codec_type"`
			CodecName    string `json:"codec_name"`
			Width        int    `json:"width"`
			Height       int    `json:"height"`
			RFrameRate   string `json:"r_frame_rate"`
			AvgFrameRate string `json:"avg_frame_rate"`
			Timecode     string `json:"timecode"`
			Tags         struct {
				Timecode string `json:"timecode"`
			} `json:"tags"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
			Tags     struct {
				Timecode string `json:"timecode"`
			} `json:"tags"`
		} `json:"format"`
	}

	if err := json.Unmarshal(out, &data); err != nil {
		return nil, fmt.Errorf("ffprobe %s: invalid JSON: %w", path, err)
	}

	result := &ProbeResult{}

	for _, s := range data.Streams {
		switch s.CodecType {
		case "video":
			result.HasVideo = true
			result.Width = s.Width
			result.Height = s.Height
			// Prefer avg_frame_rate over r_frame_rate (more accurate for VFR).
			fr := s.AvgFrameRate
			if fr == "" || fr == "0/0" {
				fr = s.RFrameRate
			}
			result.FrameRate = fr
			result.FrameRateFloat = parseFrameRate(fr)
			// Timecode can be in stream tags or directly on the stream.
			result.Timecode = s.Tags.Timecode
			if result.Timecode == "" {
				result.Timecode = s.Timecode
			}
		case "audio":
			result.HasAudio = true
			if result.AudioCodec == "" {
				result.AudioCodec = s.CodecName
			}
		}
	}

	// Format-level timecode fallback.
	if result.Timecode == "" {
		result.Timecode = data.Format.Tags.Timecode
	}

	// Duration.
	if data.Format.Duration != "" {
		result.Duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	}

	if !result.HasVideo {
		return nil, fmt.Errorf("ffprobe %s: no video stream", path)
	}

	return result, nil
}

// parseFrameRate converts a rational frame rate ("24000/1001") to float.
func parseFrameRate(fr string) float64 {
	parts := strings.SplitN(fr, "/", 2)
	if len(parts) == 1 {
		f, _ := strconv.ParseFloat(parts[0], 64)
		return f
	}
	num, err1 := strconv.ParseFloat(parts[0], 64)
	den, err2 := strconv.ParseFloat(parts[1], 64)
	if err1 != nil || err2 != nil || den == 0 {
		return 0
	}
	return num / den
}
