package plugins

import (
	"bytes"
	"context"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/community"
)

func TestWrapped(t *testing.T) {
	store := newTierTestSQLStore(t)
	ctx := t.Context()
	m := command.Message{Group: true, Chat: "test@g.us", Sender: "member@s.whatsapp.net", ModerationStore: store}
	reg, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args string) []command.Reply {
		m.Text = botPrefix() + "wrapped" + args
		var sent []command.Reply
		ok, e := reg.Dispatch(ctx, botPrefix(), m, func(_ context.Context, r command.Reply) error { sent = append(sent, r); return nil })
		if !ok || e != nil {
			t.Fatal(ok, e)
		}
		return sent
	}
	if r := run(""); len(r) != 1 || !strings.Contains(r[0].Text, "Community is off") {
		t.Fatal(r)
	}
	if err := store.SetGroupConfigField(ctx, m.Chat, "community_enabled", "1"); err != nil {
		t.Fatal(err)
	}
	if r := run(""); len(r) != 1 || !strings.Contains(r[0].Text, "No XP") {
		t.Fatal(r)
	}
	now := time.Now()
	prior := community.WeekStart(now).Add(-time.Hour)
	win := func(at time.Time) {
		_, e := store.StartRound(ctx, m.Chat, community.Round{Game: "Trivia", Answer: "4"}, at)
		if e != nil {
			t.Fatal(e)
		}
		_, won, e := store.Guess(ctx, m.Chat, "user-a", "Asha <script>", "4", at)
		if !won || e != nil {
			t.Fatal(e, won)
		}
	}
	win(prior)
	win(now)
	if err := store.ScoreChat(ctx, m.Chat, "user-b", "Leena", now); err != nil {
		t.Fatal(err)
	}
	if err := store.ScoreChat(ctx, "other@g.us", "user-c", "Other group", now); err != nil {
		t.Fatal(err)
	}
	r, e := store.WeeklyRecap(ctx, m.Chat, now)
	if e != nil || r.XP != 11 || r.Members != 2 || r.Wins != 1 || r.WinLeaders[0].Points != 1 {
		t.Fatal(r, e)
	}
	for _, theme := range []string{"dark", "light"} {
		if err := store.SetGroupConfigField(ctx, m.Chat, "welcome_theme", theme); err != nil {
			t.Fatal(err)
		}
		sent := run("")
		if len(sent) != 1 || sent[0].Image == nil || sent[0].Document != nil {
			t.Fatal("missing recap")
		}
		pic := sent[0].Image
		if _, e = jpeg.Decode(bytes.NewReader(pic.Data)); e != nil {
			t.Fatal(e)
		}
		for _, part := range []string{"*SONICOS // GROUP WRAPPED*", "── *XP leaders* ──", "── *Quiz wins* ──", "`01`  Asha <script> · 10 XP", "`01`  Asha <script> · 1", "*Scoring members:* 2"} {
			if !strings.Contains(pic.Caption, part) {
				t.Fatalf("missing %q in recap caption", part)
			}
		}
		export := run(" html")
		if len(export) != 1 || export[0].Document == nil {
			t.Fatal("missing HTML export")
		}
		doc := export[0].Document
		html := string(doc.Data)
		if !strings.Contains(html, "Asha &lt;script&gt;") || strings.Contains(html, "ZgotmplZ") || strings.Contains(html, "user-a") || strings.Contains(html, "Other group") {
			t.Fatal("unexpected HTML")
		}
	}
	if sent := run(" image"); len(sent) != 1 || sent[0].Image == nil || strings.Contains(sent[0].Image.Caption, "── *XP leaders* ──") {
		t.Fatal("image-only")
	}
	if err = store.ForgetPlayer(ctx, m.Chat, "user-a"); err != nil {
		t.Fatal(err)
	}
	r, e = store.WeeklyRecap(ctx, m.Chat, now)
	if e != nil || r.XP != 1 || r.Wins != 0 || len(r.WinLeaders) != 0 {
		t.Fatal(r, e)
	}
}

func TestWrappedTopFiveIncludeTiesAndGroupTotals(t *testing.T) {
	ctx := t.Context()
	store := newTierTestSQLStore(t)
	now := time.Now()
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "G"} {
		if err := store.ScoreChat(ctx, "group", name, name, now); err != nil {
			t.Fatal(err)
		}
	}
	r, err := store.WeeklyRecap(ctx, "group", now)
	if err != nil || len(r.XPLeaders) != 5 || r.Members != 7 || r.XP != 7 || r.XPLeaders[4].Rank != 1 || r.XPLeaders[4].Name != "E" {
		t.Fatal(r, err)
	}
}
