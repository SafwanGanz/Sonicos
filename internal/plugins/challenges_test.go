package plugins

import (
	"bytes"
	"context"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

func TestCommunityOptInAndChatCommands(t *testing.T) {
	owner.ResetForTest()
	t.Cleanup(owner.ResetForTest)
	ctx := t.Context()
	store := newTierTestSQLStore(t)
	m := command.Message{Group: true, Chat: "group@g.us", Sender: "123@s.whatsapp.net", SenderName: "Asha", ModerationStore: store, GroupService: &fakeModGroupService{info: command.GroupInfo{Participants: []command.GroupParticipant{{JID: "321@s.whatsapp.net", IsAdmin: true}}}}}
	r, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	dispatch := func(line string) command.Reply {
		m.Text = line
		var got command.Reply
		ok, err := r.Dispatch(ctx, "!", m, func(_ context.Context, res command.Reply) error { got = res; return nil })
		if err != nil || !ok {
			t.Fatal(line, err)
		}
		return got
	}
	dispatch("!community on")
	if cfg, _ := store.GetGroupConfig(ctx, m.Chat); cfg.CommunityEnabled {
		t.Fatal("unauthorized enable")
	}
	m.Text = "hello"
	if err := awardChatXP(ctx, m, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := store.Profile(ctx, m.Chat, playerID(m), time.Now()); p.XP != 0 {
		t.Fatal("opt-out ignored")
	}
	m.Sender = "321@s.whatsapp.net"
	dispatch("!community on")
	m.Sender = "123@s.whatsapp.net"
	m.Text = "hello"
	if err := awardChatXP(ctx, m, nil); err != nil {
		t.Fatal(err)
	}
	if got := dispatch("!rank weekly"); !strings.Contains(got.Text, "Asha · 1 XP") {
		t.Fatal(got.Text)
	}
	if got := dispatch("!profile"); got.Image == nil {
		t.Fatal(got.Text)
	} else if _, err := jpeg.Decode(bytes.NewReader(got.Image.Data)); err != nil {
		t.Fatal(err)
	}
	for _, game := range []string{"quiz", "mathquiz", "flag", "scramble", "emojiquiz"} {
		if got := dispatch("!" + game); !strings.Contains(got.Text, "!answer") {
			t.Fatal(got.Text)
		}
		round, err := store.StartRound(ctx, m.Chat, newChallenge(game), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if got := dispatch("!answer " + strings.ToUpper(round.Answer)); !strings.Contains(got.Text, "+10 XP") {
			t.Fatal(got.Text)
		}
	}
	if got := dispatch("!rank all"); !strings.Contains(got.Text, "51 XP") {
		t.Fatal(got.Text)
	}
	dispatch("!profile forget")
	if got := dispatch("!rank"); !strings.Contains(got.Text, "No scores") {
		t.Fatal(got.Text)
	}
	m.Sender = "321@s.whatsapp.net"
	dispatch("!community off")
	if got := dispatch("!quiz"); !strings.Contains(got.Text, "is off") {
		t.Fatal(got.Text)
	}
}

func TestStudioAndProfileUseGroupTheme(t *testing.T) {
	ctx := t.Context()
	store := newTierTestSQLStore(t)
	m := command.Message{Group: true, Chat: "group@g.us", Sender: "123@s.whatsapp.net", SenderName: "Asha", ModerationStore: store}
	if err := store.SetGroupConfigField(ctx, m.Chat, "community_enabled", "1"); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"light", "dark"} {
		if err := store.SetGroupConfigField(ctx, m.Chat, "welcome_theme", theme); err != nil {
			t.Fatal(err)
		}
		count := 0
		check := func(_ context.Context, r command.Reply) error {
			if r.Image == nil {
				t.Fatal(r.Text)
			}
			img, err := jpeg.Decode(bytes.NewReader(r.Image.Data))
			if err != nil {
				t.Fatal(err)
			}
			red, _, _, _ := img.At(5, 5).RGBA()
			if (red > 32768) != (theme == "light") {
				t.Fatalf("wrong %s background: %d", theme, red)
			}
			count++
			return nil
		}
		if err := communityCommand(ctx, m, "profile", nil, check); err != nil {
			t.Fatal(err)
		}
		if err := photoFX(ctx, m, "palette", "", command.Attachment{Kind: command.MediaImage, Data: tinyTestPNGBytes()}, check); err != nil {
			t.Fatal(err)
		}
		if count != 2 {
			t.Fatal(count)
		}
	}
}
