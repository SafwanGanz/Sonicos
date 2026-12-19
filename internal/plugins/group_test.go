package plugins

import (
	"bytes"
	"context"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/SafwanGanz/Sonicos/internal/commands"
)

type stubGroupService struct {
	command.GroupService
	info   command.GroupInfo
	joined []command.GroupInfo
}

func (s *stubGroupService) GetInfo(_ context.Context, _ string) (command.GroupInfo, error) {
	return s.info, nil
}

func (s *stubGroupService) ListJoined(_ context.Context) ([]command.GroupInfo, error) {
	return s.joined, nil
}

func TestGroupInfoReturnsBannerAndStructuredCaption(t *testing.T) {
	msg := command.Message{
		Chat:   "1203630001@g.us",
		Sender: "15551234567@s.whatsapp.net",
		Group:  true,
		GroupService: &stubGroupService{
			info: command.GroupInfo{
				JID:          "1203630001@g.us",
				Name:         "Builders Hub",
				Topic:        "Build fast, ship clean.",
				Owner:        "15559990000@s.whatsapp.net",
				Locked:       true,
				Approval:     true,
				EphemeralSec: 86400,
				Participants: []command.GroupParticipant{
					{JID: "15559990000@s.whatsapp.net", IsAdmin: true},
					{JID: "15551234567@s.whatsapp.net"},
				},
			},
		},
	}

	var got command.Reply
	if err := groupInfo(context.Background(), msg, nil, func(_ context.Context, r command.Reply) error {
		got = r
		return nil
	}); err != nil {
		t.Fatalf("groupInfo returned error: %v", err)
	}

	if got.Image == nil || got.Image.Width != 1600 || got.Image.Height != 720 || len(got.Image.Thumb) == 0 {
		t.Fatalf("expected 1600x720 ImageReply with thumb, got %+v", got.Image)
	}
	if _, err := jpeg.Decode(bytes.NewReader(got.Image.Data)); err != nil {
		t.Fatalf("decoded invalid JPEG from !groupinfo: %v", err)
	}

	caption := got.Image.Caption
	for _, want := range []string{
		"*Builders Hub*\n━━━━━━━━━━━━━━━━━━━━━",
		"── *Details* ──",
		"> *Owner:* @15559990000",
		"> *Add Members:* Admins only  ·  *Disappearing:* 24 hours",
		"── *Description* ──",
		"> Build fast, ship clean.",
	} {
		if !strings.Contains(caption, want) {
			t.Fatalf("expected !groupinfo caption to contain %q, got:\n%s", want, caption)
		}
	}

	// Metrics/flags rendered in the banner must NOT be duplicated in the caption.
	for _, duplicate := range []string{"*Messages:*", "*Edit Info:*", "*Approval:*"} {
		if strings.Contains(caption, duplicate) {
			t.Fatalf("did not expect banner metric %q repeated in !groupinfo caption:\n%s", duplicate, caption)
		}
	}
}
