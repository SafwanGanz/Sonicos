package streaming

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

func TestActiveCallMatchesGroup(t *testing.T) {
	tests := []struct {
		name        string
		activeGroup string
		requested   string
		want        bool
	}{
		{name: "same group", activeGroup: "group-a@g.us", requested: "group-a@g.us", want: true},
		{name: "different group", activeGroup: "group-a@g.us", requested: "group-b@g.us", want: false},
		{name: "incoming call with unknown group", requested: "group-a@g.us", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := activeCallMatchesGroup(tt.activeGroup, tt.requested); got != tt.want {
				t.Fatalf("activeCallMatchesGroup(%q, %q) = %t, want %t",
					tt.activeGroup, tt.requested, got, tt.want)
			}
		})
	}
}

func TestConvertToWAVExtractsAudioFromQuotedMedia(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG_PATH")
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if _, err := exec.LookPath(ffmpeg); err != nil {
		t.Skipf("ffmpeg not found: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tests := []struct {
		name string
		ext  string
		args []string
	}{
		{
			name: "audio",
			ext:  "mp3",
			args: []string{"-f", "lavfi", "-i", "sine=frequency=880:duration=1", "-c:a", "libmp3lame"},
		},
		{
			name: "video audio track",
			ext:  "mp4",
			args: []string{
				"-f", "lavfi", "-i", "testsrc=size=160x120:rate=15:duration=1",
				"-f", "lavfi", "-i", "sine=frequency=880:duration=1",
				"-c:v", "mpeg4", "-c:a", "aac", "-shortest",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inputPath := filepath.Join(t.TempDir(), "sample."+tt.ext)
			args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}
			args = append(args, tt.args...)
			args = append(args, inputPath)
			cmd := exec.CommandContext(ctx, ffmpeg, args...)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("generate test media: %v: %s", err, output)
			}
			input, err := os.ReadFile(inputPath)
			if err != nil {
				t.Fatalf("read test media: %v", err)
			}

			wavPath, err := ConvertToWAV(ctx, input)
			if err != nil {
				t.Fatalf("convert media to wav: %v", err)
			}
			defer os.Remove(wavPath)

			source, err := meowcaller.WAVFile(wavPath)
			if err != nil {
				t.Fatalf("open converted wav: %v", err)
			}
			defer source.Close()
			frame, err := source.ReadFrame()
			if err != nil {
				t.Fatalf("read converted audio frame: %v", err)
			}

			var sumSquares float64
			for _, sample := range frame {
				sumSquares += float64(sample * sample)
			}
			rms := math.Sqrt(sumSquares / float64(len(frame)))
			if rms < 0.01 {
				t.Fatalf("converted audio is silent: RMS=%f", rms)
			}
		})
	}
}
