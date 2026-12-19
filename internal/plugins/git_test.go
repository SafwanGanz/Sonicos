package plugins

import (
	"bytes"
	"context"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestGitCommandAlwaysReturnsBannerAndFormattedCaption(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	calls := 0
	oldCache := defaultGitStatsCache
	t.Cleanup(func() { defaultGitStatsCache = oldCache })

	defaultGitStatsCache = &gitStatsCache{
		now: func() time.Time { return now },
		fetchFn: func(context.Context) (gitRepoStats, error) {
			calls++
			return gitRepoStats{
				Stars:     3,
				Forks:     4,
				Language:  "Go",
				License:   "MIT",
				UpdatedAt: now.Add(-24 * time.Hour),
				Valid:     true,
			}, nil
		},
	}

	// Call once cleanly without any subcommand arguments and verify stats cache hits on second call.
	var got command.Reply
	if err := gitInfo(context.Background(), command.Message{}, nil, func(_ context.Context, r command.Reply) error {
		got = r
		return nil
	}); err != nil {
		t.Fatalf("gitInfo returned error: %v", err)
	}
	if err := gitInfo(context.Background(), command.Message{}, nil, func(context.Context, command.Reply) error { return nil }); err != nil {
		t.Fatalf("second gitInfo returned error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 cached GitHub fetch across two calls, got %d", calls)
	}

	if got.Image == nil || got.Image.Width != 1600 || got.Image.Height != 680 || len(got.Image.Thumb) == 0 {
		t.Fatalf("expected 1600x680 ImageReply with thumb, got %+v", got.Image)
	}
	if _, err := jpeg.Decode(bytes.NewReader(got.Image.Data)); err != nil {
		t.Fatalf("decoded invalid JPEG from !git: %v", err)
	}

	caption := got.Image.Caption
	for _, want := range []string{
		"*Sonicos*",
		"── *Official Website & Docs* ──",
		"> " + sonicosWebsiteURL,
		"── *Main Repository* ──",
		"> " + sonicosMainRepoURL,
		"*3* Stars  ·  *4* Forks",
		"── *Builders* ──",
		"- *Safwan Ganz* — _Creator & Lead Dev_",
		"Arshad Rafi",
		"Modder SoulKid",
	} {
		if !strings.Contains(caption, want) {
			t.Fatalf("expected !git caption to contain %q, got:\n%s", want, caption)
		}
	}

	for _, unwanted := range []string{
		"SonicOS",
		"Cigarfeine/Sonicos",
		"Safwan's GitHub",
		"Highlights",
		"!git card",
	} {
		if strings.Contains(caption, unwanted) {
			t.Fatalf("did not expect !git caption to contain %q, got:\n%s", unwanted, caption)
		}
	}
}
