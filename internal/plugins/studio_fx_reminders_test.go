package plugins

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
)

type staticMediaSource struct {
	att command.Attachment
}

func (s staticMediaSource) Download(_ context.Context) (command.Attachment, error) {
	return s.att, nil
}

func tinyTestPNGBytes() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(0, 0, color.RGBA{255, 80, 40, 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestParseWallClockAndMediaReminderStaging(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.Local)

	d1, c1, err := parseOneOffReminderWhen([]string{"21:30", "Dinner"}, now)
	if err != nil || c1 != 1 || d1 != 7*time.Hour+30*time.Minute {
		t.Fatalf("expected 7h30m consumed=1, got d=%v c=%d err=%v", d1, c1, err)
	}

	d2, c2, err := parseOneOffReminderWhen([]string{"9:00am", "Rollover"}, now)
	if err != nil || c2 != 1 || d2 != 19*time.Hour {
		t.Fatalf("expected tomorrow 9am (19h), got d=%v c=%d err=%v", d2, c2, err)
	}

	d3, c3, err := parseOneOffReminderWhen([]string{"2026-12-13", "10:15", "Meeting"}, now)
	if err != nil || c3 != 2 || d3 != 20*time.Hour+15*time.Minute {
		t.Fatalf("expected 2026-12-13 10:15 consumed=2 (20h15m), got d=%v c=%d err=%v", d3, c3, err)
	}

	store := openAccessTestStore(t)
	var replies []string
	replyFn := func(_ context.Context, r command.Reply) error {
		replies = append(replies, r.Text)
		return nil
	}

	pngData := tinyTestPNGBytes()
	msg := command.Message{
		Chat:            "1203630001@g.us",
		Sender:          "15550001111@s.whatsapp.net",
		Group:           true,
		ModerationStore: store,
		QuotedMedia: staticMediaSource{
			att: command.Attachment{
				Kind:     command.MediaImage,
				MIMEType: "image/png",
				Data:     pngData,
			},
		},
	}
	if err := remindCmd(context.Background(), msg, []string{"21:30"}, replyFn); err != nil {
		t.Fatalf("media remind: %v", err)
	}
	if len(replies) == 0 || !strings.Contains(replies[0], "[image attached]") {
		t.Fatalf("expected image attached confirmation, got %v", replies)
	}

	rems, err := store.ListReminders(context.Background(), msg.Chat)
	if err != nil || len(rems) != 1 {
		t.Fatalf("expected 1 reminder, got %+v err=%v", rems, err)
	}
	if rems[0].MediaKind != "image" || rems[0].MediaScopeKey == "" {
		t.Fatalf("expected media metadata persisted on reminder, got %+v", rems[0])
	}
	staged, ok, err := store.LoadStage(context.Background(), rems[0].MediaScopeKey)
	if err != nil || !ok || !bytes.Equal(staged.Data, pngData) {
		t.Fatalf("expected staged media present, ok=%v err=%v", ok, err)
	}
}

func TestMediaFXPDFSingleAndMultiPage(t *testing.T) {
	store := openAccessTestStore(t)
	pngData := tinyTestPNGBytes()

	var docReplies []*command.DocumentReply
	var textReplies []string
	replyFn := func(_ context.Context, r command.Reply) error {
		if r.Document != nil {
			docReplies = append(docReplies, r.Document)
		}
		if r.Text != "" {
			textReplies = append(textReplies, r.Text)
		}
		return nil
	}

	baseMsg := command.Message{
		Chat:            "15550001111@s.whatsapp.net",
		Sender:          "15550001111@s.whatsapp.net",
		ModerationStore: store,
		QuotedMedia: staticMediaSource{
			att: command.Attachment{Kind: command.MediaImage, MIMEType: "image/png", Data: pngData},
		},
	}

	if err := mediaFXCmd(context.Background(), baseMsg, []string{"pdf", "add"}, replyFn); err != nil {
		t.Fatalf("fx pdf add: %v", err)
	}
	if len(textReplies) == 0 || !strings.Contains(textReplies[0], "Added page *1*") {
		t.Fatalf("expected queue confirmation, got %v", textReplies)
	}
	if err := mediaFXCmd(context.Background(), baseMsg, []string{"pdf", "build"}, replyFn); err != nil {
		t.Fatalf("fx pdf build: %v", err)
	}
	if len(docReplies) != 1 || docReplies[0].MIMEType != "application/pdf" || !strings.Contains(string(docReplies[0].Data), "/Count 2") {
		t.Fatalf("expected 2-page PDF document, got docs=%d", len(docReplies))
	}
}

func TestStudioPhotoShortcuts(t *testing.T) {
	msg := command.Message{Chat: "group@g.us", Sender: "user@s.whatsapp.net", ModerationStore: openAccessTestStore(t), QuotedMedia: staticMediaSource{att: command.Attachment{Kind: command.MediaImage, MIMEType: "image/png", Data: tinyTestPNGBytes()}}}
	for _, input := range []string{"meme Hi | Hello", "watermark Local", "palette", "collage", "collage", "collage", "collage clear"} {
		msg.Text = botPrefix() + input
		_, args, _ := command.ParseArgs(msg.Text, botPrefix())
		var got command.Reply
		if err := mediaFXCmd(t.Context(), msg, args, func(_ context.Context, r command.Reply) error { got = r; return nil }); err != nil {
			t.Fatal(err)
		}
		if got.Image == nil {
			if input == "collage" && strings.Contains(got.Text, "saved") || input == "collage clear" && strings.Contains(got.Text, "Cleared") {
				continue
			}
			t.Fatal(input, got.Text)
		}
		if _, format, e := image.DecodeConfig(bytes.NewReader(got.Image.Data)); e != nil || format != "jpeg" {
			t.Fatal(input, format, e)
		}
	}
}
