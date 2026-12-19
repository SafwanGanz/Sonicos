package media

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// Filters are built exclusively from presets and validated numbers. User text
// (captions, watermarks) is rendered separately in Go.
func advancedFX(ctx context.Context, dir, path, kind, effect string, args []string, info Info) (FXResult, error) {
	video := kind == "video" && info.HasVideo
	image := (kind == "image" || kind == "sticker") && info.HasVideo
	sound := info.HasAudio && (video || kind == "audio")
	var af, vf string
	var mute, still bool
	base := []string{"-y", "-filter_threads", "1", "-protocol_whitelist", "file", "-i", path, "-map_metadata", "-1", "-map_chapters", "-1", "-sn", "-dn"}
	switch effect {
	case "speed", "slowmo":
		rate := 0.5
		if effect == "speed" {
			if len(args) != 1 {
				return FXResult{}, fmt.Errorf("choose a speed from 0.5 to 2, e.g. speed 1.5")
			}
			var err error
			rate, err = strconv.ParseFloat(args[0], 64)
			if err != nil || math.IsNaN(rate) || rate < 0.5 || rate > 2 {
				return FXResult{}, fmt.Errorf("speed must be between 0.5 and 2")
			}
		}
		if image {
			return FXResult{}, fmt.Errorf("speed requires audio or video")
		}
		if video {
			vf = fmt.Sprintf("setpts=(PTS-STARTPTS)/%.6f", rate)
		}
		if sound {
			af = fmt.Sprintf("atempo=%.6f", rate)
		}
	case "reverse":
		if image || info.Duration <= 0 || info.Duration > 15 {
			return FXResult{}, fmt.Errorf("reverse needs an audio or video clip up to 15 seconds; trim it first")
		}
		// Reverse buffers all frames. Bound the frame count and dimensions before buffering.
		if video {
			vf = "trim=duration=15,fps=20,scale=480:480:force_original_aspect_ratio=decrease,format=yuv420p,reverse"
		}
		if sound {
			af = "atrim=duration=15,areverse"
		}
	case "mutevideo", "mute":
		if !video {
			return FXResult{}, fmt.Errorf("mutevideo needs a video")
		}
		mute = true
	case "thumbnail":
		if !video {
			return FXResult{}, fmt.Errorf("thumbnail needs a video")
		}
		if len(args) > 0 {
			pos, err := strconv.ParseFloat(args[0], 64)
			if err != nil || math.IsNaN(pos) || pos < 0 || pos >= info.Duration {
				return FXResult{}, fmt.Errorf("choose a frame time in seconds within this video")
			}
			base = append(base, "-ss", fmt.Sprintf("%.6f", pos))
		}
		still = true
	case "blur", "pixelate", "enhance", "mono", "grayscale", "upscale":
		if !video && !image {
			return FXResult{}, fmt.Errorf("this filter needs an image or video")
		}
		switch effect {
		case "blur":
			vf = "gblur=sigma=12"
		case "pixelate":
			vf = "pixelize=w=16:h=16"
		case "enhance":
			vf = "eq=contrast=1.06:saturation=1.14,unsharp=5:5:0.7"
		case "mono", "grayscale":
			vf = "hue=s=0"
		case "upscale":
			if max(info.Width, info.Height) > 2048 {
				return FXResult{}, fmt.Errorf("2× scaling supports inputs up to 2048 pixels per side")
			}
			vf = "scale=iw*2:ih*2:flags=lanczos"
		}
	case "reverb":
		af = "aecho=0.8:0.82:45|90|150:0.35|0.22|0.12"
	case "8d":
		af = "aformat=channel_layouts=stereo,apulsator=hz=0.12:amount=0.9"
	case "denoise":
		af = "afftdn=nf=-25"
	case "normalize":
		af = "loudnorm=I=-16:TP=-1.5:LRA=11,aresample=44100"
	case "ringtone":
		if !sound {
			return FXResult{}, fmt.Errorf("ringtone requires audio")
		}
		video = false
		af = "atrim=duration=30,afade=t=in:d=0.25,afade=t=out:st=28:d=2"
	default:
		return FXResult{}, fmt.Errorf("unknown fx preset %q", effect)
	}
	if af != "" && !sound {
		return FXResult{}, fmt.Errorf("this effect requires a sound track")
	}
	var out, mime, outputKind string
	if image || still {
		out, mime, outputKind = "result.png", "image/png", "image"
		base = append(base, "-frames:v", "1", "-an")
	} else if video {
		out, mime, outputKind = "result.mp4", "video/mp4", "video"
		if vf != "" {
			vf += ","
		}
		vf += "pad=ceil(iw/2)*2:ceil(ih/2)*2"
		base = append(base, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-movflags", "+faststart")
		if mute {
			base = append(base, "-an")
		} else {
			base = append(base, "-c:a", "aac", "-b:a", "160k")
		}
	} else if sound {
		out, mime, outputKind = "result.mp3", "audio/mpeg", "audio"
		base = append(base, "-vn", "-c:a", "libmp3lame", "-b:a", "192k")
	} else {
		return FXResult{}, fmt.Errorf("unsupported media for %s", effect)
	}
	if vf != "" {
		base = append(base, "-vf", vf)
	}
	if af != "" {
		base = append(base, "-af", af)
	}
	dest := filepath.Join(dir, out)
	if err := runFFmpeg(ctx, append(base, "-threads", "2", "-fs", "52428800", dest)...); err != nil {
		return FXResult{}, fmt.Errorf("could not apply %s to this file", effect)
	}
	return readFXFile(dest, outputKind, mime, "sonicos-"+strings.ToLower(effect)+filepath.Ext(out))
}
