package plugins

import (
	"bytes"
	"context"
	"errors"
	"image"
	"strings"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestEnhanceCompareAndProgress(t *testing.T) {
	original := tinyTestPNGBytes()
	registry, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"enhance compare", "fx enhance compare", "enhance"} {
		t.Run(input, func(t *testing.T) {
			msg := command.Message{SupportsMessageEdits: true, Text: botPrefix() + input, QuotedMedia: staticMediaSource{att: command.Attachment{Data: original, MIMEType: "image/png", Kind: command.MediaImage}}}
			var stages []string
			var results int
			_, err := registry.Dispatch(t.Context(), botPrefix(), msg, func(_ context.Context, r command.Reply) error {
				if s := r.Status; s != nil {
					if len(stages) == 0 {
						if s.ID != "" || s.OnSent == nil {
							t.Fatal("missing initial status")
						}
						s.OnSent("one")
					} else if s.ID != "one" {
						t.Fatal("unexpected status target", s.ID)
					}
					stages = append(stages, s.Text)
					return nil
				}
				results++
				if input == "enhance" {
					if r.Image == nil || r.Album != nil {
						t.Fatalf("expected single enhanced image: %s", r.Text)
					}
					return nil
				}
				if r.Album == nil || len(r.Album.Items) != 2 || !r.Album.RequireAll {
					t.Fatalf("missing comparison: %s", r.Text)
				}
				before, after := r.Album.Items[0], r.Album.Items[1]
				if !bytes.Equal(before.Data, original) || !strings.Contains(before.Caption, "Original") || !strings.Contains(after.Caption, "Enhanced") {
					t.Fatal("incorrect album order or captions")
				}
				if _, _, err := image.Decode(bytes.NewReader(after.Data)); err != nil {
					t.Fatal(err)
				}
				return nil
			})
			if err != nil || results != 1 || len(stages) < 3 || !strings.Contains(stages[len(stages)-1], "Ready.") {
				t.Fatal(err, results, stages)
			}
		})
	}
}

func TestDownloadProgressResumesAfterPollAndReportsFailure(t *testing.T) {
	msg := command.Message{SupportsMessageEdits: true}
	var statuses []string
	deliverErr := errors.New("upload failed")
	err := withProgress(t.Context(), msg, func(_ context.Context, r command.Reply) error {
		if r.Status == nil {
			return deliverErr
		}
		if r.Status.ID != "existing" || r.Status.OnSent != nil {
			t.Fatal("poll opened another status")
		}
		statuses = append(statuses, r.Status.Text)
		return nil
	}, "DOWNLOADER", "Downloading…", "existing", func(ctx context.Context, reply command.ReplyFunc) error {
		if progressID(ctx) != "existing" {
			t.Fatal("lost poll status")
		}
		return reply(ctx, command.Reply{Audio: &command.AudioReply{}})
	})
	if !errors.Is(err, deliverErr) || len(statuses) != 3 || !strings.Contains(statuses[2], "Couldn’t complete") {
		t.Fatal(err, statuses)
	}
}

func TestFailedStatusEditStillDeliversMedia(t *testing.T) {
	var mediaSent bool
	err := withProgress(t.Context(), command.Message{SupportsMessageEdits: true}, func(_ context.Context, r command.Reply) error {
		if s := r.Status; s != nil {
			if s.OnSent != nil {
				s.OnSent("own-message")
				return nil
			}
			return errors.New("edit unavailable")
		}
		mediaSent = r.Image != nil
		return nil
	}, "MEDIA STUDIO", "Preparing…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		return reply(ctx, command.Reply{Image: &command.ImageReply{Data: tinyTestPNGBytes()}})
	})
	if err != nil || !mediaSent {
		t.Fatalf("media sent=%v, error=%v", mediaSent, err)
	}
}
