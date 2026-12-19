package command

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/owner"
)

type memIdempotency struct {
	mu   sync.Mutex
	seen map[string]bool
}

func newMemIdempotency() *memIdempotency {
	return &memIdempotency{seen: make(map[string]bool)}
}

func (m *memIdempotency) Begin(_ context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen[key] {
		return "", false, nil
	}
	m.seen[key] = true
	return "tok", true, nil
}

func (m *memIdempotency) Complete(context.Context, string, string) error { return nil }
func (m *memIdempotency) Release(_ context.Context, key, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.seen, key)
	return nil
}
func (m *memIdempotency) Close() error { return nil }

func newTestProcessor(t *testing.T, reg *Registry) *Processor {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	proc, err := NewProcessor(reg, newMemIdempotency(), "!", 5*time.Second, logger)
	if err != nil {
		t.Fatalf("NewProcessor: %v", err)
	}
	return proc
}

func TestProcessorReactsWaitingThenThumbsUpOnValidCommand(t *testing.T) {
	reg := NewRegistry()
	called := false
	if err := reg.Register(Command{
		Name: "ping",
		Handler: func(ctx context.Context, msg Message, args []string, reply ReplyFunc) error {
			called = true
			return reply(ctx, Reply{Text: "pong"})
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var replies []Reply
	err := proc.Handle(context.Background(), Message{
		ID:   "m1",
		Chat: "123@s.whatsapp.net",
		Text: "!ping",
	}, func(_ context.Context, r Reply) error {
		mu.Lock()
		replies = append(replies, r)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !called {
		t.Fatal("expected command handler to be called")
	}
	if len(replies) != 3 {
		t.Fatalf("expected 3 replies (⏳ + text + 👍), got %d: %+v", len(replies), replies)
	}
	var reactions []string
	var sawPong bool
	for _, r := range replies {
		if r.Reaction != "" {
			reactions = append(reactions, r.Reaction)
		}
		if r.Text == "pong" {
			sawPong = true
		}
	}
	if !sawPong || len(reactions) != 2 || reactions[0] != "⏳" || reactions[1] != "👍" {
		t.Fatalf("expected [⏳ 👍] reactions and pong text, got reactions=%v replies=%+v", reactions, replies)
	}
}

func TestProcessorReactsCrossOnCommandError(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(Command{
		Name: "fail",
		Handler: func(context.Context, Message, []string, ReplyFunc) error {
			return errors.New("boom")
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var reactions []string
	err := proc.Handle(context.Background(), Message{
		ID:   "m_err",
		Chat: "123@s.whatsapp.net",
		Text: "!fail",
	}, func(_ context.Context, r Reply) error {
		if r.Reaction != "" {
			mu.Lock()
			reactions = append(reactions, r.Reaction)
			mu.Unlock()
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected Handle to return command error")
	}
	if len(reactions) != 2 || reactions[0] != "⏳" || reactions[1] != "❌" {
		t.Fatalf("expected [⏳ ❌] reactions on failure, got %v", reactions)
	}
}

func TestProcessorDoesNotReactOnUnknownCommand(t *testing.T) {
	reg := NewRegistry()
	proc := newTestProcessor(t, reg)

	var replies []Reply
	err := proc.Handle(context.Background(), Message{
		ID:   "m2",
		Chat: "123@s.whatsapp.net",
		Text: "!doesnotexist",
	}, func(_ context.Context, r Reply) error {
		replies = append(replies, r)
		return nil
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(replies) != 1 {
		t.Fatalf("expected 1 reply (unknown command text only), got %d", len(replies))
	}
	if replies[0].Reaction != "" {
		t.Fatalf("did not expect reaction on unknown command, got %q", replies[0].Reaction)
	}
	if replies[0].Text == "" {
		t.Fatal("expected unknown command text reply")
	}
}

func TestProcessorIgnoresReactionFailure(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(Command{
		Name: "ok",
		Handler: func(ctx context.Context, msg Message, args []string, reply ReplyFunc) error {
			return reply(ctx, Reply{Text: "done"})
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var textReplies []string
	err := proc.Handle(context.Background(), Message{
		ID:   "m3",
		Chat: "123@s.whatsapp.net",
		Text: "!ok",
	}, func(_ context.Context, r Reply) error {
		if r.Reaction != "" {
			return errors.New("reaction send failed")
		}
		mu.Lock()
		textReplies = append(textReplies, r.Text)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("expected Handle to succeed even if reaction fails, got: %v", err)
	}
	if len(textReplies) != 1 || textReplies[0] != "done" {
		t.Fatalf("expected command reply 'done', got %v", textReplies)
	}
}

func TestProcessorDispatchesPollVoteInDMAndGroupWithoutWatchers(t *testing.T) {
	reg := NewRegistry()
	watcherCalled := 0
	reg.Watch(func(context.Context, Message, ReplyFunc) error {
		watcherCalled++
		return nil
	})

	var pollCalls []string
	reg.RegisterPollHandler(func(_ context.Context, msg Message, _ ReplyFunc) error {
		pollCalls = append(pollCalls, msg.PollVote.PollMessageID)
		return nil
	})

	proc := newTestProcessor(t, reg)

	// DM poll vote
	err := proc.Handle(context.Background(), Message{
		ID:    "v1",
		Chat:  "111@s.whatsapp.net",
		Group: false,
		PollVote: &PollVote{
			PollMessageID:  "poll-dm",
			SelectedHashes: [][]byte{{1, 2, 3}},
		},
	}, func(context.Context, Reply) error { return nil })
	if err != nil {
		t.Fatalf("DM poll vote Handle: %v", err)
	}

	// Group poll vote including FromMe: true
	err = proc.Handle(context.Background(), Message{
		ID:     "v2",
		Chat:   "999@g.us",
		Group:  true,
		FromMe: true,
		PollVote: &PollVote{
			PollMessageID:  "poll-group",
			SelectedHashes: [][]byte{{4, 5, 6}},
		},
	}, func(context.Context, Reply) error { return nil })
	if err != nil {
		t.Fatalf("Group poll vote Handle: %v", err)
	}

	if watcherCalled != 0 {
		t.Fatalf("expected watchers not to run for poll votes, ran %d times", watcherCalled)
	}
	if len(pollCalls) != 2 || pollCalls[0] != "poll-dm" || pollCalls[1] != "poll-group" {
		t.Fatalf("unexpected pollCalls: %v", pollCalls)
	}
}

type stubModStore struct {
	ModerationStore
	configs map[string]GroupConfig
}

func (s *stubModStore) GetGroupConfig(_ context.Context, chatJID string) (GroupConfig, error) {
	if cfg, ok := s.configs[chatJID]; ok {
		return cfg, nil
	}
	return GroupConfig{BotEnabled: true, ModerationEnabled: true}, nil
}

type stubGroupSvc struct {
	GroupService
	info GroupInfo
}

func (s *stubGroupSvc) GetInfo(context.Context, string) (GroupInfo, error) {
	return s.info, nil
}

func TestProcessorPrivateModeSilencesNonAuthorizedAndAllowsSudoAndFromMe(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	owner.Set([]string{"15550001111"})
	owner.SetEnvSudo([]string{"15550002222"})
	owner.SetMode(owner.ModePrivate)

	reg := NewRegistry()
	pingCalls := 0
	if err := reg.Register(Command{
		Name: "ping",
		Handler: func(ctx context.Context, msg Message, args []string, reply ReplyFunc) error {
			pingCalls++
			return reply(ctx, Reply{Text: "pong"})
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	watcherCalls := 0
	reg.Watch(func(context.Context, Message, ReplyFunc) error {
		watcherCalls++
		return nil
	})
	pollCalls := 0
	reg.RegisterPollHandler(func(context.Context, Message, ReplyFunc) error {
		pollCalls++
		return nil
	})

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var replies []Reply
	collect := func(_ context.Context, r Reply) error {
		mu.Lock()
		replies = append(replies, r)
		mu.Unlock()
		return nil
	}

	// Stranger known command, unknown command, watcher, and poll vote must be silently ignored.
	for _, msg := range []Message{
		{ID: "p1", Chat: "15559999999@s.whatsapp.net", Sender: "15559999999@s.whatsapp.net", Text: "!ping"},
		{ID: "p2", Chat: "15559999999@s.whatsapp.net", Sender: "15559999999@s.whatsapp.net", Text: "!doesnotexist"},
		{ID: "p3", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "hello"},
		{ID: "p4", Chat: "15559999999@s.whatsapp.net", Sender: "15559999999@s.whatsapp.net", PollVote: &PollVote{PollMessageID: "poll1"}},
	} {
		if err := proc.Handle(context.Background(), msg, collect); err != nil {
			t.Fatalf("Handle(%s): %v", msg.ID, err)
		}
	}
	if pingCalls != 0 || watcherCalls != 0 || pollCalls != 0 || len(replies) != 0 {
		t.Fatalf("expected total silence in private mode for stranger, got ping=%d watch=%d poll=%d replies=%d", pingCalls, watcherCalls, pollCalls, len(replies))
	}

	// Sudo addressed via LID with PN in SenderAlt must work.
	if err := proc.Handle(context.Background(), Message{
		ID:        "p5",
		Chat:      "998877@lid",
		Sender:    "998877@lid",
		SenderAlt: "15550002222@s.whatsapp.net",
		Text:      "!ping",
	}, collect); err != nil {
		t.Fatalf("sudo Handle: %v", err)
	}
	// FromMe must work.
	if err := proc.Handle(context.Background(), Message{
		ID:     "p6",
		Chat:   "1203630001@g.us",
		Group:  true,
		FromMe: true,
		Sender: "15550000001@s.whatsapp.net",
		Text:   "!ping",
	}, collect); err != nil {
		t.Fatalf("fromMe Handle: %v", err)
	}
	if pingCalls != 2 {
		t.Fatalf("expected sudo + fromMe to invoke ping twice, got %d", pingCalls)
	}
}

func TestProcessorDisabledChatGroupAndDMSilencesAllExceptBotRescue(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	owner.Set([]string{"15550001111"})

	reg := NewRegistry()
	pingCalls := 0
	botCalls := 0
	botStatusCalls := 0
	_ = reg.Register(Command{
		Name: "ping",
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			pingCalls++
			return reply(ctx, Reply{Text: "pong"})
		},
	})
	_ = reg.Register(Command{
		Name:       "bot",
		Permission: string(PermSudo),
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			botCalls++
			return reply(ctx, Reply{Text: "bot ok"})
		},
	})
	_ = reg.Register(Command{
		Name:       "botstatus",
		Permission: string(PermSudo),
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			botStatusCalls++
			return reply(ctx, Reply{Text: "botstatus ok"})
		},
	})
	watcherCalls := 0
	reg.Watch(func(context.Context, Message, ReplyFunc) error {
		watcherCalls++
		return nil
	})
	pollCalls := 0
	reg.RegisterPollHandler(func(context.Context, Message, ReplyFunc) error {
		pollCalls++
		return nil
	})

	store := &stubModStore{
		configs: map[string]GroupConfig{
			"1203630001@g.us":            {BotEnabled: false, ModerationEnabled: true},
			"15558887777@s.whatsapp.net": {BotEnabled: false, ModerationEnabled: true},
		},
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var replies []Reply
	collect := func(_ context.Context, r Reply) error {
		mu.Lock()
		replies = append(replies, r)
		mu.Unlock()
		return nil
	}

	// Disabled group & disabled DM (matched via ChatAlt LID->PN): known, unknown, watcher, poll must be silent.
	for _, msg := range []Message{
		{ID: "d1", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", Text: "!ping", ModerationStore: store},
		{ID: "d2", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", Text: "!notreal", ModerationStore: store},
		{ID: "d3", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "chatting", ModerationStore: store},
		{ID: "d4", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", PollVote: &PollVote{PollMessageID: "p1"}, ModerationStore: store},
		{ID: "d5", Chat: "998811@lid", ChatAlt: "15558887777@s.whatsapp.net", Sender: "998811@lid", SenderAlt: "15558887777@s.whatsapp.net", Text: "!ping", ModerationStore: store},
		{ID: "d6", Chat: "998811@lid", ChatAlt: "15558887777@s.whatsapp.net", Sender: "998811@lid", SenderAlt: "15558887777@s.whatsapp.net", Text: "!unknown", ModerationStore: store},
	} {
		if err := proc.Handle(context.Background(), msg, collect); err != nil {
			t.Fatalf("Handle(%s): %v", msg.ID, err)
		}
	}
	if pingCalls != 0 || watcherCalls != 0 || pollCalls != 0 || len(replies) != 0 {
		t.Fatalf("expected full silence in disabled chats, got ping=%d watch=%d poll=%d replies=%d", pingCalls, watcherCalls, pollCalls, len(replies))
	}

	// Non-authorized user cannot run !bot or !botstatus in a disabled chat.
	if err := proc.Handle(context.Background(), Message{
		ID: "d7", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "!bot on", ModerationStore: store,
	}, collect); err != nil {
		t.Fatalf("Handle d7: %v", err)
	}
	if err := proc.Handle(context.Background(), Message{
		ID: "d7b", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "!botstatus", ModerationStore: store,
	}, collect); err != nil {
		t.Fatalf("Handle d7b: %v", err)
	}
	if botCalls != 0 || botStatusCalls != 0 || len(replies) != 0 {
		t.Fatalf("stranger must stay silenced on !bot/!botstatus in disabled chat, got botCalls=%d botStatusCalls=%d replies=%d", botCalls, botStatusCalls, len(replies))
	}

	// Owner can still run !bot on and !botstatus inside the disabled chat.
	if err := proc.Handle(context.Background(), Message{
		ID: "d8", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", Text: "!bot on", ModerationStore: store,
	}, collect); err != nil {
		t.Fatalf("Handle d8: %v", err)
	}
	if botCalls != 1 {
		t.Fatalf("expected owner !bot rescue call, got %d", botCalls)
	}
	if err := proc.Handle(context.Background(), Message{
		ID: "d9", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", Text: "!botstatus", ModerationStore: store,
	}, collect); err != nil {
		t.Fatalf("Handle d9: %v", err)
	}
	if botStatusCalls != 1 {
		t.Fatalf("expected owner !botstatus rescue call, got %d", botStatusCalls)
	}
}

func TestProcessorCommandPermissionsAndAdminOnlyBypass(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	owner.Set([]string{"15550001111"})
	owner.SetEnvSudo([]string{"15550002222"})

	reg := NewRegistry()
	ownerCalls, sudoCalls, normalCalls := 0, 0, 0
	_ = reg.Register(Command{
		Name:       "priv",
		Permission: string(PermOwner),
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			ownerCalls++
			return reply(ctx, Reply{Text: "owner ok"})
		},
	})
	_ = reg.Register(Command{
		Name:       "sudocmd",
		Permission: string(PermSudo),
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			sudoCalls++
			return reply(ctx, Reply{Text: "sudo ok"})
		},
	})
	_ = reg.Register(Command{
		Name: "hi",
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			normalCalls++
			return reply(ctx, Reply{Text: "hello"})
		},
	})

	store := &stubModStore{
		configs: map[string]GroupConfig{
			"1203630001@g.us": {BotEnabled: true, ModerationEnabled: true, AdminOnlyCommands: true},
		},
	}
	grpSvc := &stubGroupSvc{
		info: GroupInfo{
			JID: "1203630001@g.us",
			Participants: []GroupParticipant{
				{JID: "15550002222@s.whatsapp.net", IsAdmin: false},
				{JID: "15559999999@s.whatsapp.net", IsAdmin: false},
			},
		},
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var lastText string
	collect := func(_ context.Context, r Reply) error {
		if r.Text != "" {
			mu.Lock()
			lastText = r.Text
			mu.Unlock()
		}
		return nil
	}

	// Sudo blocked from PermOwner.
	_ = proc.Handle(context.Background(), Message{ID: "c1", Chat: "1@s.whatsapp.net", Sender: "15550002222@s.whatsapp.net", Text: "!priv"}, collect)
	if ownerCalls != 0 || lastText != "Only the bot owner can use this command." {
		t.Fatalf("expected sudo blocked from PermOwner, ownerCalls=%d lastText=%q", ownerCalls, lastText)
	}
	// Owner allowed for PermOwner.
	_ = proc.Handle(context.Background(), Message{ID: "c2", Chat: "1@s.whatsapp.net", Sender: "15550001111@s.whatsapp.net", Text: "!priv"}, collect)
	if ownerCalls != 1 {
		t.Fatalf("expected owner allowed for PermOwner, got %d", ownerCalls)
	}
	// Stranger blocked from PermSudo.
	_ = proc.Handle(context.Background(), Message{ID: "c3", Chat: "1@s.whatsapp.net", Sender: "15559999999@s.whatsapp.net", Text: "!sudocmd"}, collect)
	if sudoCalls != 0 || lastText != "Only the bot owner or sudo users can use this command." {
		t.Fatalf("expected stranger blocked from PermSudo, sudoCalls=%d lastText=%q", sudoCalls, lastText)
	}
	// Sudo allowed for PermSudo.
	_ = proc.Handle(context.Background(), Message{ID: "c4", Chat: "1@s.whatsapp.net", Sender: "15550002222@s.whatsapp.net", Text: "!sudocmd"}, collect)
	if sudoCalls != 1 {
		t.Fatalf("expected sudo allowed for PermSudo, got %d", sudoCalls)
	}
	// Non-admin Sudo bypasses AdminOnlyCommands in group; non-admin stranger is blocked.
	_ = proc.Handle(context.Background(), Message{
		ID: "c5", Chat: "1203630001@g.us", Group: true, Sender: "15550002222@s.whatsapp.net", Text: "!hi", ModerationStore: store, GroupService: grpSvc,
	}, collect)
	_ = proc.Handle(context.Background(), Message{
		ID: "c6", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "!hi", ModerationStore: store, GroupService: grpSvc,
	}, collect)
	if normalCalls != 1 {
		t.Fatalf("expected sudo to bypass AdminOnlyCommands and stranger blocked, normalCalls=%d", normalCalls)
	}
}

func TestProcessorDynamicAndPrefixlessMode(t *testing.T) {
	t.Cleanup(ResetPrefixForTest)

	reg := NewRegistry()
	pingCalls := 0
	_ = reg.Register(Command{
		Name: "ping",
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			pingCalls++
			return reply(ctx, Reply{Text: "pong"})
		},
	})
	watcherCalls := 0
	reg.Watch(func(context.Context, Message, ReplyFunc) error {
		watcherCalls++
		return nil
	})

	proc := newTestProcessor(t, reg)
	SetCurrentPrefix("!")
	proc.SetPrefixFunc(CurrentPrefix)

	var mu sync.Mutex
	var replies []Reply
	collect := func(_ context.Context, r Reply) error {
		mu.Lock()
		replies = append(replies, r)
		mu.Unlock()
		return nil
	}

	// Switch prefix to "." dynamically.
	SetCurrentPrefix(".")
	if err := proc.Handle(context.Background(), Message{ID: "dp1", Chat: "1@s.whatsapp.net", Text: "!ping"}, collect); err != nil {
		t.Fatalf("old prefix Handle: %v", err)
	}
	if pingCalls != 0 {
		t.Fatalf("old prefix !ping must not trigger after switch to '.', pingCalls=%d", pingCalls)
	}
	if err := proc.Handle(context.Background(), Message{ID: "dp2", Chat: "1@s.whatsapp.net", Text: ".ping"}, collect); err != nil {
		t.Fatalf("new prefix Handle: %v", err)
	}
	if pingCalls != 1 {
		t.Fatalf("expected .ping to trigger, got pingCalls=%d", pingCalls)
	}

	// Turn prefix OFF (prefixless mode).
	SetCurrentPrefix("")
	replies = nil
	if err := proc.Handle(context.Background(), Message{ID: "dp3", Chat: "1@s.whatsapp.net", Text: "ping"}, collect); err != nil {
		t.Fatalf("prefixless ping Handle: %v", err)
	}
	if pingCalls != 2 {
		t.Fatalf("expected prefixless ping to trigger, got pingCalls=%d", pingCalls)
	}

	// Normal chat message in prefixless mode must NOT reply "Unknown command" and must reach group watchers.
	replies = nil
	if err := proc.Handle(context.Background(), Message{ID: "dp4", Chat: "1203630001@g.us", Group: true, Sender: "2@s.whatsapp.net", Text: "hello everyone"}, collect); err != nil {
		t.Fatalf("prefixless chat Handle: %v", err)
	}
	if len(replies) != 0 || watcherCalls != 1 {
		t.Fatalf("expected no unknown-command reply and 1 watcher call, got replies=%d watchers=%d", len(replies), watcherCalls)
	}
}

func TestProcessorPerGroupSudoOnlyMode(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	owner.Set([]string{"15550001111"})
	owner.SetEnvSudo([]string{"15550002222"})
	owner.SetMode(owner.ModePublic)

	reg := NewRegistry()
	pingCalls := 0
	watcherCalls := 0
	pollCalls := 0
	_ = reg.Register(Command{
		Name: "ping",
		Handler: func(ctx context.Context, _ Message, _ []string, reply ReplyFunc) error {
			pingCalls++
			return reply(ctx, Reply{Text: "pong"})
		},
	})
	reg.Watch(func(context.Context, Message, ReplyFunc) error {
		watcherCalls++
		return nil
	})
	reg.RegisterPollHandler(func(context.Context, Message, ReplyFunc) error {
		pollCalls++
		return nil
	})

	store := &stubModStore{
		configs: map[string]GroupConfig{
			"1203630001@g.us": {BotEnabled: true, ModerationEnabled: true, SudoOnly: true},
			"1203630002@g.us": {BotEnabled: true, ModerationEnabled: true, SudoOnly: false},
		},
	}
	grpSvc := &stubGroupSvc{
		info: GroupInfo{
			JID: "1203630001@g.us",
			Participants: []GroupParticipant{
				{JID: "15557777777@s.whatsapp.net", IsAdmin: true},
				{JID: "15559999999@s.whatsapp.net", IsAdmin: false},
			},
		},
	}

	proc := newTestProcessor(t, reg)
	var mu sync.Mutex
	var texts []string
	collect := func(_ context.Context, r Reply) error {
		if r.Text != "" {
			mu.Lock()
			texts = append(texts, r.Text)
			mu.Unlock()
		}
		return nil
	}

	// Private group: non-sudo stranger & non-sudo group admin must be silently ignored on commands, unknown commands, watchers, and poll votes.
	for _, msg := range []Message{
		{ID: "sp1", Chat: "1203630001@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "!ping", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp2", Chat: "1203630001@g.us", Group: true, Sender: "15557777777@s.whatsapp.net", Text: "!ping", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp3", Chat: "1203630001@g.us", Group: true, Sender: "15557777777@s.whatsapp.net", Text: "!unknown", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp4", Chat: "1203630001@g.us", Group: true, Sender: "15557777777@s.whatsapp.net", Text: "normal msg", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp5", Chat: "1203630001@g.us", Group: true, Sender: "15557777777@s.whatsapp.net", PollVote: &PollVote{PollMessageID: "p1"}, ModerationStore: store, GroupService: grpSvc},
	} {
		if err := proc.Handle(context.Background(), msg, collect); err != nil {
			t.Fatalf("Handle(%s): %v", msg.ID, err)
		}
	}
	if pingCalls != 0 || watcherCalls != 0 || pollCalls != 0 || len(texts) != 0 {
		t.Fatalf("expected non-sudo member & group admin completely ignored in private group, got ping=%d watcher=%d poll=%d texts=%v", pingCalls, watcherCalls, pollCalls, texts)
	}

	// Private group: owner and sudo succeed.
	for _, msg := range []Message{
		{ID: "sp6", Chat: "1203630001@g.us", Group: true, Sender: "15550001111@s.whatsapp.net", Text: "!ping", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp7", Chat: "1203630001@g.us", Group: true, Sender: "15550002222@s.whatsapp.net", Text: "!ping", ModerationStore: store, GroupService: grpSvc},
		{ID: "sp8", Chat: "1203630001@g.us", Group: true, Sender: "15550002222@s.whatsapp.net", PollVote: &PollVote{PollMessageID: "p1"}, ModerationStore: store, GroupService: grpSvc},
	} {
		if err := proc.Handle(context.Background(), msg, collect); err != nil {
			t.Fatalf("Handle(%s): %v", msg.ID, err)
		}
	}
	if pingCalls != 2 || pollCalls != 1 {
		t.Fatalf("expected owner and sudo allowed in private group, got ping=%d poll=%d", pingCalls, pollCalls)
	}

	// Public group: regular member still succeeds.
	if err := proc.Handle(context.Background(), Message{
		ID: "sp9", Chat: "1203630002@g.us", Group: true, Sender: "15559999999@s.whatsapp.net", Text: "!ping", ModerationStore: store,
	}, collect); err != nil {
		t.Fatalf("Handle(sp9): %v", err)
	}
	if pingCalls != 3 {
		t.Fatalf("expected stranger allowed in public group, got ping=%d", pingCalls)
	}
}

type failingPolicy struct{ ModerationStore }

func (failingPolicy) GetGroupConfig(context.Context, string) (GroupConfig, error) {
	return GroupConfig{}, errors.New("database unavailable")
}

type failingGroup struct{ GroupService }

func (failingGroup) GetInfo(context.Context, string) (GroupInfo, error) {
	return GroupInfo{}, errors.New("unavailable")
}

func TestGroupGuardStopsCommandsAndPassiveHandlers(t *testing.T) {
	owner.ResetForTest()
	t.Cleanup(owner.ResetForTest)
	reg := NewRegistry()
	calls := 0
	reg.SetGroupGuard(func(context.Context, Message, ReplyFunc) (bool, error) { calls++; return true, nil })
	reg.Watch(func(context.Context, Message, ReplyFunc) error { t.Error("passive handler ran"); return nil })
	if err := reg.Register(Command{Name: "ping", Handler: func(context.Context, Message, []string, ReplyFunc) error { t.Error("command ran"); return nil }}); err != nil {
		t.Fatal(err)
	}
	proc := newTestProcessor(t, reg)
	for _, text := range []string{"!unknown", "!ping", "plain text", "!ping"} {
		err := proc.Handle(t.Context(), Message{Group: true, ID: text, Chat: "group", Sender: "123", Text: text}, func(context.Context, Reply) error { t.Error("unexpected reply"); return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("guard called %d times", calls)
	}
}

func TestAccessLookupFailuresDoNotAuthorize(t *testing.T) {
	owner.ResetForTest()
	t.Cleanup(owner.ResetForTest)
	reg := NewRegistry()
	if err := reg.Register(Command{Name: "go", Handler: func(context.Context, Message, []string, ReplyFunc) error {
		t.Error("unauthorized dispatch")
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	proc := newTestProcessor(t, reg)
	msg := Message{Chat: "g", Sender: "123", Group: true, Text: "!go", ID: "a", ModerationStore: failingPolicy{}}
	reply := func(context.Context, Reply) error { return nil }
	if err := proc.Handle(t.Context(), msg, reply); err == nil {
		t.Fatal("storage failure should be retryable")
	}
	msg.ModerationStore = &stubModStore{configs: map[string]GroupConfig{"g": {BotEnabled: true, AdminOnlyCommands: true}}}
	for _, svc := range []GroupService{nil, failingGroup{}} {
		msg.ID += "1"
		msg.GroupService = svc
		if err := proc.Handle(t.Context(), msg, reply); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStyledRestrictionReplies(t *testing.T) {
	reg := NewRegistry()
	err := reg.Register(Command{Name: "tool", Aliases: []string{"alias"}, ReplySection: "MEDIA STUDIO", Handler: func(context.Context, Message, []string, ReplyFunc) error { t.Fatal("disabled command ran"); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	p := newTestProcessor(t, reg)
	msg := Message{Text: ".alias", Group: true}
	for _, cfg := range []GroupConfig{{BotEnabled: true, DisabledCommands: []string{"alias"}}, {BotEnabled: true, AdminOnlyCommands: true}} {
		replies := 0
		dispatched := false
		handled, err := p.checkAndDispatchCommand(t.Context(), ".", msg, func(_ context.Context, r Reply) error {
			if r.Reaction != "" {
				return nil
			}
			replies++
			if !strings.HasPrefix(r.Text, "*SONICOS // MEDIA STUDIO*\n"+MenuRule+"\n\n> ") || strings.Contains(r.Text, "■ SONICOS") {
				t.Fatal(r.Text)
			}
			return nil
		}, cfg, &dispatched)
		if err != nil || !handled || dispatched || replies != 1 {
			t.Fatal(err, handled, dispatched, replies)
		}
	}
}
