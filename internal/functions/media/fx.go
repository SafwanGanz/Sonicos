package media

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// FXResult holds transformed media output produced by ApplyFX or MixTracks.
type FXResult struct {
	Data     []byte
	Kind     string // "audio", "video", "image", "document"
	MIMEType string
	FileName string
}

// ApplyFX applies a single studio effect preset to image, audio, or video bytes
// using ffmpeg/ffprobe.
func ApplyFX(ctx context.Context, input []byte, inputKind, preset string, args []string) (FXResult, error) {
	if len(input) == 0 {
		return FXResult{}, fmt.Errorf("input media is empty")
	}
	tmpDir, err := os.MkdirTemp("", "sonicos-fx-*")
	if err != nil {
		return FXResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	inPath := filepath.Join(tmpDir, "input.bin")
	if err := os.WriteFile(inPath, input, 0o600); err != nil {
		return FXResult{}, err
	}

	info, err := Probe(ctx, inPath)
	if err != nil {
		return FXResult{}, fmt.Errorf("could not read media; check the file and FFprobe installation")
	}
	if int64(info.Width)*int64(info.Height) > 24000000 {
		return FXResult{}, fmt.Errorf("image or video exceeds 24 megapixels")
	}
	isVideo := info.HasVideo && (info.Duration > 0 || inputKind == "video")
	isAudioOnly := !isVideo && (info.HasAudio || inputKind == "audio")
	isImage := inputKind == "image" || inputKind == "sticker" || (info.HasVideo && !info.HasAudio && info.Duration == 0)

	if strings.EqualFold(strings.TrimSpace(preset), "speed") && len(args) == 0 {
		preset = "fast"
	}
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "bass", "bassboost":
		if !info.HasAudio && !isAudioOnly {
			return FXResult{}, fmt.Errorf("bass effect requires audio or video with sound")
		}
		if isVideo {
			outPath := filepath.Join(tmpDir, "bass.mp4")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-c:v", "copy", "-af", "bass=g=12:f=110:w=0.6,acompressor=threshold=-12dB:ratio=4", "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "video", "video/mp4", "sonicos-bass.mp4")
		}
		outPath := filepath.Join(tmpDir, "bass.mp3")
		if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vn", "-af", "bass=g=12:f=110:w=0.6,acompressor=threshold=-12dB:ratio=4", "-c:a", "libmp3lame", "-b:a", "192k", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-bass.mp3")

	case "slow", "slowed", "lofi":
		if !info.HasAudio && !isAudioOnly {
			return FXResult{}, fmt.Errorf("slow effect requires audio or video with sound")
		}
		if isVideo {
			outPath := filepath.Join(tmpDir, "slow.mp4")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", "setpts=PTS/0.85", "-af", "asetrate=44100*0.85,aresample=44100,aecho=0.8:0.88:50:0.35", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-crf", "26", "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "video", "video/mp4", "sonicos-slow.mp4")
		}
		outPath := filepath.Join(tmpDir, "slow.mp3")
		if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vn", "-af", "asetrate=44100*0.85,aresample=44100,aecho=0.8:0.88:50:0.35", "-c:a", "libmp3lame", "-b:a", "192k", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-slow.mp3")

	case "nightcore", "fast":
		if !info.HasAudio && !isAudioOnly {
			return FXResult{}, fmt.Errorf("fast/nightcore effect requires audio or video with sound")
		}
		if isVideo {
			outPath := filepath.Join(tmpDir, "fast.mp4")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", "setpts=PTS/1.25", "-af", "asetrate=44100*1.25,aresample=44100", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-crf", "26", "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "video", "video/mp4", "sonicos-fast.mp4")
		}
		outPath := filepath.Join(tmpDir, "fast.mp3")
		if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vn", "-af", "asetrate=44100*1.25,aresample=44100", "-c:a", "libmp3lame", "-b:a", "192k", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-fast.mp3")

	case "trim", "cut":
		if len(args) < 2 {
			return FXResult{}, fmt.Errorf("usage: trim <start> <end> (e.g. 5 15 or 0:05 0:20)")
		}
		startArg := sanitizeTimestampArg(args[0])
		endArg := sanitizeTimestampArg(args[1])
		if startArg == "" || endArg == "" {
			return FXResult{}, fmt.Errorf("invalid trim timestamps (use seconds like 5 15 or mm:ss like 0:05 0:20)")
		}
		if isVideo {
			outPath := filepath.Join(tmpDir, "trim.mp4")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-ss", startArg, "-to", endArg, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-crf", "24", "-c:a", "aac", "-movflags", "+faststart", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "video", "video/mp4", "sonicos-trim.mp4")
		}
		if isAudioOnly || info.HasAudio {
			outPath := filepath.Join(tmpDir, "trim.mp3")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-ss", startArg, "-to", endArg, "-vn", "-c:a", "libmp3lame", "-b:a", "192k", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-trim.mp3")
		}
		return FXResult{}, fmt.Errorf("trim works on audio or video")

	case "circle", "round":
		if !isImage && inputKind != "sticker" {
			return FXResult{}, fmt.Errorf("circle on images crops to a round PNG (use !ptv for circular video notes)")
		}
		outPath := filepath.Join(tmpDir, "circle.png")
		vf := "crop='min(iw,ih)':'min(iw,ih)',scale=512:512,format=rgba,geq=r='r(X,Y)':g='g(X,Y)':b='b(X,Y)':a='if(lte(hypot(X-W/2,Y-H/2),min(W,H)/2-1),255,0)'"
		if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", vf, "-frames:v", "1", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "image", "image/png", "sonicos-circle.png")

	case "gif":
		if !isVideo && inputKind != "video" {
			return FXResult{}, fmt.Errorf("gif conversion requires a video or animated media")
		}
		outPath := filepath.Join(tmpDir, "anim.gif")
		vf := "fps=12,scale='min(360,iw)':-1:flags=lanczos,split[s0][s1];[s0]palettegen[p];[s1][p]paletteuse"
		if err := runFFmpeg(ctx, "-y", "-t", "10", "-i", inPath, "-vf", vf, "-loop", "0", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "document", "image/gif", "sonicos.gif")

	case "compress", "shrink":
		if isVideo {
			outPath := filepath.Join(tmpDir, "compressed.mp4")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", "scale='min(720,iw)':-2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-crf", "32", "-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "video", "video/mp4", "sonicos-compressed.mp4")
		}
		if isImage {
			outPath := filepath.Join(tmpDir, "compressed.jpg")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", "scale='min(1280,iw)':-1", "-q:v", "8", "-frames:v", "1", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "image", "image/jpeg", "sonicos-compressed.jpg")
		}
		if isAudioOnly || info.HasAudio {
			outPath := filepath.Join(tmpDir, "compressed.mp3")
			if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vn", "-c:a", "libmp3lame", "-b:a", "64k", outPath); err != nil {
				return FXResult{}, err
			}
			return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-compressed.mp3")
		}
		return FXResult{}, fmt.Errorf("unsupported media type for compress")

	case "rotate", "rot":
		dir := "90"
		if len(args) > 0 {
			dir = strings.ToLower(strings.TrimSpace(args[0]))
		}
		var vf string
		switch dir {
		case "90", "r", "right", "cw":
			vf = "transpose=1"
		case "270", "l", "left", "ccw":
			vf = "transpose=2"
		case "180":
			vf = "hflip,vflip"
		default:
			return FXResult{}, fmt.Errorf("rotation must be 90 (right), 180, or 270 (left)")
		}
		return applyVisualFilter(ctx, tmpDir, inPath, isVideo, vf, "rotate")

	case "flip", "mirror":
		dir := "h"
		if len(args) > 0 {
			dir = strings.ToLower(strings.TrimSpace(args[0]))
		}
		vf := "hflip"
		if strings.HasPrefix(dir, "v") {
			vf = "vflip"
		}
		return applyVisualFilter(ctx, tmpDir, inPath, isVideo, vf, "flip")

	default:
		return advancedFX(ctx, tmpDir, inPath, inputKind, strings.ToLower(strings.TrimSpace(preset)), args, info)
	}
}

// MixTracks overlays staged audio onto a visual (image/video) or blends two audio
// clips into a single output file.
func MixTracks(ctx context.Context, first []byte, firstKind string, second []byte, secondKind string) (FXResult, error) {
	if len(first) == 0 || len(second) == 0 {
		return FXResult{}, fmt.Errorf("both media tracks are required for mixing")
	}
	tmpDir, err := os.MkdirTemp("", "sonicos-mix-*")
	if err != nil {
		return FXResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	p1 := filepath.Join(tmpDir, "track1.bin")
	p2 := filepath.Join(tmpDir, "track2.bin")
	if err := os.WriteFile(p1, first, 0o600); err != nil {
		return FXResult{}, err
	}
	if err := os.WriteFile(p2, second, 0o600); err != nil {
		return FXResult{}, err
	}

	visualFirst := firstKind == "video" || firstKind == "image"
	visualSecond := secondKind == "video" || secondKind == "image"

	if visualFirst && secondKind == "audio" {
		return mixVisualWithAudio(ctx, tmpDir, p1, firstKind, p2)
	}
	if visualSecond && firstKind == "audio" {
		return mixVisualWithAudio(ctx, tmpDir, p2, secondKind, p1)
	}
	if firstKind == "audio" && secondKind == "audio" {
		outPath := filepath.Join(tmpDir, "mixed.mp3")
		if err := runFFmpeg(ctx, "-y", "-i", p1, "-i", p2, "-filter_complex", "amix=inputs=2:duration=shortest:dropout_transition=2", "-c:a", "libmp3lame", "-b:a", "192k", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "audio", "audio/mpeg", "sonicos-mix.mp3")
	}
	return FXResult{}, fmt.Errorf("mix combines an audio track with an image, video, or second audio track")
}

func mixVisualWithAudio(ctx context.Context, tmpDir, visualPath, visualKind, audioPath string) (FXResult, error) {
	outPath := filepath.Join(tmpDir, "mixed.mp4")
	if visualKind == "image" {
		if err := runFFmpeg(ctx, "-y", "-loop", "1", "-i", visualPath, "-i", audioPath, "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:v", "libx264", "-tune", "stillimage", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-c:a", "aac", "-b:a", "192k", "-shortest", "-movflags", "+faststart", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "video", "video/mp4", "sonicos-mix.mp4")
	}
	if err := runFFmpeg(ctx, "-y", "-i", visualPath, "-i", audioPath, "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-shortest", "-movflags", "+faststart", outPath); err != nil {
		return FXResult{}, err
	}
	return readFXFile(outPath, "video", "video/mp4", "sonicos-mix.mp4")
}

func applyVisualFilter(ctx context.Context, tmpDir, inPath string, isVideo bool, vf, tag string) (FXResult, error) {
	if isVideo {
		outPath := filepath.Join(tmpDir, tag+".mp4")
		if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", vf, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-crf", "26", "-c:a", "copy", "-movflags", "+faststart", outPath); err != nil {
			return FXResult{}, err
		}
		return readFXFile(outPath, "video", "video/mp4", "sonicos-"+tag+".mp4")
	}
	outPath := filepath.Join(tmpDir, tag+".png")
	if err := runFFmpeg(ctx, "-y", "-i", inPath, "-vf", vf, "-frames:v", "1", outPath); err != nil {
		return FXResult{}, err
	}
	return readFXFile(outPath, "image", "image/png", "sonicos-"+tag+".png")
}

func readFXFile(path, kind, mime, name string) (FXResult, error) {
	if st, err := os.Stat(path); err != nil || st.Size() >= 50<<20 {
		return FXResult{}, fmt.Errorf("no usable output under 50 MiB; try a shorter clip")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return FXResult{}, err
	}
	if len(data) == 0 {
		return FXResult{}, fmt.Errorf("ffmpeg produced empty output")
	}
	return FXResult{
		Data:     data,
		Kind:     kind,
		MIMEType: mime,
		FileName: name,
	}, nil
}

func runFFmpeg(ctx context.Context, args ...string) error {
	full := append([]string{"-hide_banner", "-loglevel", "error"}, args...)
	cmd := exec.CommandContext(ctx, ffmpegPath(), full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func sanitizeTimestampArg(raw string) string {
	s := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(raw), "s"))
	if s == "" {
		return ""
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	parts := strings.Split(s, ":")
	if len(parts) >= 2 && len(parts) <= 3 {
		for _, p := range parts {
			if _, err := strconv.Atoi(p); err != nil {
				return ""
			}
		}
		return s
	}
	return ""
}
