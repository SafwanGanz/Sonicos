package media

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStudioGeneratedMedia(t *testing.T) {
	for _, tool := range []string{ffmpegPath(), ffprobePath()} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "fixture.mp4")
	cmd := exec.CommandContext(ctx, ffmpegPath(), "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=24:duration=2", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:v", "libx264", "-c:a", "aac", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, fx := range []string{"speed", "slowmo", "reverse", "mutevideo", "thumbnail", "normalize", "8d", "ringtone", "denoise", "reverb", "enhance", "grayscale", "blur", "pixelate", "upscale"} {
		t.Run(fx, func(t *testing.T) {
			res, err := ApplyFX(ctx, data, "video", fx, []string{"1.5"})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, res.FileName)
			if err = os.WriteFile(path, res.Data, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := Probe(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if err = ValidateDecode(ctx, path); err != nil {
				t.Fatal(err)
			}
			switch fx {
			case "thumbnail":
				if res.Kind != "image" || info.Width != 160 {
					t.Fatal(info)
				}
			case "mutevideo":
				if info.HasAudio || !info.HasVideo {
					t.Fatal(info)
				}
			case "speed":
				if !info.HasAudio || info.Duration < 1.2 || info.Duration > 1.6 {
					t.Fatal(info)
				}
			case "slowmo":
				if info.Duration < 3.8 || info.Duration > 4.2 {
					t.Fatal(info)
				}
			case "ringtone":
				if info.HasVideo || !info.HasAudio {
					t.Fatal(info)
				}
			default:
				if !info.HasVideo || !info.HasAudio {
					t.Fatal(info)
				}
			}
		})
	}
	srcImage := makeTestPNG(80, 60, color.RGBA{250, 80, 60, 255})
	for _, fx := range []string{"blur", "pixelate", "upscale", "enhance", "grayscale"} {
		res, err := ApplyFX(ctx, srcImage, "image", fx, nil)
		if err != nil {
			t.Errorf("%s: %v", fx, err)
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(res.Data))
		if err != nil {
			t.Fatal(err)
		}
		if fx == "upscale" && img.Bounds().Dx() != 160 {
			t.Fatal("wrong size")
		}
	}
	for _, speed := range []string{"NaN", "Inf", "-1", "0.49", "3", "1;abc"} {
		if _, err := ApplyFX(ctx, data, "video", "speed", []string{speed}); err == nil {
			t.Errorf("accepted %q", speed)
		}
	}
}

func TestStudioAudioOnly(t *testing.T) {
	if _, err := exec.LookPath(ffmpegPath()); err != nil {
		t.Skip("ffmpeg missing")
	}
	raw, err := exec.Command(ffmpegPath(), "-v", "error", "-f", "lavfi", "-i", "sine=frequency=200:duration=0.5", "-f", "wav", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range []string{"normalize", "denoise", "reverb", "8d", "reverse", "speed", "ringtone"} {
		res, err := ApplyFX(t.Context(), raw, "audio", effect, []string{"1.2"})
		if err != nil || res.Kind != "audio" || len(res.Data) == 0 {
			t.Errorf("%s %v", effect, err)
		}
	}
}
