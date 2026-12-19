package plugins

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	"github.com/SafwanGanz/Sonicos/internal/queue"
)

func interactionRunner(t *testing.T) func(command.Message) command.Reply {
	all, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	r := command.NewRegistry()
	for _, name := range []string{"quiz", "answer", "fx"} {
		c, _ := all.Lookup(name)
		if err := r.Register(c); err != nil {
			t.Fatal(err)
		}
	}
	r.RegisterInteraction(resolveQuotedAnswer)
	r.RegisterInteraction(resolveStudioVote)
	p, err := command.NewProcessor(r, queue.NewMemory(), botPrefix(), time.Minute, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	return func(m command.Message) command.Reply {
		seq++
		m.ID = fmt.Sprint(seq)
		var got command.Reply
		err := p.Handle(t.Context(), m, func(_ context.Context, v command.Reply) error {
			if v.Reaction != "" {
				return nil
			}
			got = v
			if v.OnTextSent != nil {
				return v.OnTextSent("posted-" + m.ID)
			}
			if v.Poll != nil {
				v.Poll.OnSent("poll-" + m.ID)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
}

func TestSwipeQuizAnswer(t *testing.T) {
	store := newTierTestSQLStore(t)
	ctx := t.Context()
	m := command.Message{Group: true, Sender: "11@s.whatsapp.net", Chat: "g@g.us", ModerationStore: store}
	if err := store.SetGroupConfigField(ctx, m.Chat, "community_enabled", "1"); err != nil {
		t.Fatal(err)
	}
	run := interactionRunner(t)
	m.Text = botPrefix() + "quiz"
	if got := run(m); !strings.Contains(got.Text, "Swipe to reply") {
		t.Fatal(got.Text)
	}
	m.QuotedMessageID = "posted-1"
	m.Text = "incorrect"
	if got := run(m); !strings.Contains(got.Text, "Try again") {
		t.Fatal(got.Text)
	}
	if err := store.ClearRound(ctx, m.Chat); err != nil {
		t.Fatal(err)
	}
	round, err := store.StartRound(ctx, m.Chat, community.Round{Game: "Quick maths", Prompt: "2 + 2?", Answer: "4"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.BindPrompt(ctx, round.Token, "new-prompt"); err != nil {
		t.Fatal(err)
	}
	m.Text = "4"
	if got := run(m); got.Text != "" {
		t.Fatal("accepted stale quote", got.Text)
	}
	m.QuotedMessageID = "new-prompt"
	if got := run(m); !strings.Contains(got.Text, "+10 XP") || len(got.Mentions) != 1 {
		t.Fatal(got.Text)
	}
	if got := run(m); got.Text != "" {
		t.Fatal("duplicate reply", got.Text)
	}
	score, err := store.Profile(ctx, m.Chat, playerID(m), time.Now())
	if err != nil || score.XP != 10 || score.Wins != 1 {
		t.Fatal(score, err)
	}
}

func TestStudioPhotoVote(t *testing.T) {
	run := interactionRunner(t)
	m := command.Message{Group: true, Chat: "g@g.us", Sender: "11@s.whatsapp.net", Text: botPrefix() + "studio", QuotedMediaKind: command.MediaImage, QuotedMedia: staticMediaSource{att: command.Attachment{Kind: command.MediaImage, Data: tinyTestPNGBytes(), MIMEType: "image/png"}}}
	got := run(m)
	if got.Poll == nil || got.Poll.SelectableCount != 1 {
		t.Fatal("missing studio poll", got.Text)
	}
	hash := sha256.Sum256([]byte("Before and after"))
	m = command.Message{Group: true, Chat: "g@g.us", Sender: "22@s.whatsapp.net", PollVote: &command.PollVote{PollMessageID: "poll-1", SelectedHashes: [][]byte{hash[:]}}}
	if got := run(m); got.Album != nil || got.Text != "" {
		t.Fatal("another member claimed the poll")
	}
	m.Sender = "11@s.whatsapp.net"
	m.Chat = "other@g.us"
	if got := run(m); got.Album != nil {
		t.Fatal("cross-chat vote")
	}
	m.Chat = "g@g.us"
	got = run(m)
	if got.Album == nil || len(got.Album.Items) != 2 {
		t.Fatal("missing album", got.Text)
	}
	if got := run(m); got.Album != nil {
		t.Fatal("duplicate edit")
	}
}

func TestStudioVoteRespectsCurrentGroupSettings(t *testing.T) {
	run := interactionRunner(t)
	store := newTierTestSQLStore(t)
	m := command.Message{Group: true, Chat: "studio@g.us", Sender: "11@s.whatsapp.net", ModerationStore: store, Text: botPrefix() + "studio", QuotedMediaKind: command.MediaImage, QuotedMedia: staticMediaSource{att: command.Attachment{Kind: command.MediaImage, Data: tinyTestPNGBytes()}}}
	m.QuotedViewOnce = true
	if got := run(m); got.Poll != nil || !strings.Contains(got.Text, "regular media") {
		t.Fatal("view-once media offered for editing")
	}
	m.QuotedViewOnce = false
	if got := run(m); got.Poll == nil {
		t.Fatal("missing poll")
	}
	if err := store.SetGroupConfigField(t.Context(), m.Chat, "disabled_commands", "enhance"); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("Enhance"))
	m.Text = ""
	m.PollVote = &command.PollVote{PollMessageID: "poll-2", SelectedHashes: [][]byte{hash[:]}}
	if got := run(m); got.Image != nil || !strings.Contains(got.Text, "disabled") {
		t.Fatal("edit permission bypass", got.Text)
	}
}
