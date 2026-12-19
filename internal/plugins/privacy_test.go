package plugins

import (
	"context"
	"strings"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
)

func TestPrivacyCommandsPersistenceAndRevealVV(t *testing.T) {
	privacy.Default().ResetForTest()
	t.Cleanup(privacy.Default().ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()

	var replies []command.Reply
	replyFn := func(_ context.Context, r command.Reply) error {
		replies = append(replies, r)
		return nil
	}

	msg := command.Message{
		Chat:            "1203630001@g.us",
		Sender:          "15550001111@s.whatsapp.net",
		Group:           true,
		ModerationStore: store,
		QuotedText:      "Secret caption",
		QuotedMedia: staticMediaSource{
			att: command.Attachment{Kind: command.MediaImage, MIMEType: "image/png", Data: tinyTestPNGBytes()},
		},
	}

	if err := antiDeleteCmd(ctx, msg, []string{"here"}, replyFn); err != nil {
		t.Fatalf("antiDeleteCmd here: %v", err)
	}
	if !privacy.Default().IsAntiDeleteChatEnabled(msg.Chat) {
		t.Fatalf("expected antidelete scoped chat %q enabled, got %+v", msg.Chat, privacy.Default().Config())
	}
	if got := privacy.Default().ResolveAntiDeleteTarget(msg.Chat); got != msg.Chat {
		t.Fatalf("expected resolved antidelete target %q for scoped chat, got %q", msg.Chat, got)
	}
	if got := privacy.Default().ResolveAntiDeleteTarget("1203639999@g.us"); got != "off" {
		t.Fatalf("expected unscoped chat antidelete target off, got %q", got)
	}

	if err := autoVVCmd(ctx, msg, []string{"owner"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd owner: %v", err)
	}
	if got := privacy.Default().Config().AutoVVTarget; got != "owner" {
		t.Fatalf("expected autovv target owner, got %q", got)
	}

	if err := autoStatusCmd(ctx, msg, []string{"view", "on"}, replyFn); err != nil {
		t.Fatalf("autoStatusCmd view on: %v", err)
	}
	if err := autoStatusCmd(ctx, msg, []string{"like", "on"}, replyFn); err != nil {
		t.Fatalf("autoStatusCmd like on: %v", err)
	}
	if err := autoStatusCmd(ctx, msg, []string{"emojis", "🔥", "💯"}, replyFn); err != nil {
		t.Fatalf("autoStatusCmd emojis: %v", err)
	}
	cfg := privacy.Default().Config()
	if !cfg.AutoStatusView || !cfg.AutoStatusLike || len(cfg.AutoStatusEmojis) != 2 {
		t.Fatalf("unexpected autostatus config: %+v", cfg)
	}

	// Verify persistence survives reload into a fresh manager.
	fresh := privacy.NewManager()
	fresh.LoadFromStore(ctx, store)
	fcfg := fresh.Config()
	if !fresh.IsAntiDeleteChatEnabled(msg.Chat) || fcfg.AutoVVTarget != "owner" || !fcfg.AutoStatusView || !fcfg.AutoStatusLike {
		t.Fatalf("reloaded privacy config mismatch: %+v", fcfg)
	}

	// Verify !vv reveals quoted media with caption.
	replies = nil
	if err := revealViewOnceCmd(ctx, msg, nil, replyFn); err != nil {
		t.Fatalf("revealViewOnceCmd: %v", err)
	}
	if len(replies) != 1 || replies[0].Image == nil || !strings.Contains(replies[0].Image.Caption, "Secret caption") {
		t.Fatalf("expected revealed image reply with caption, got %+v", replies)
	}

	// Verify stripped Desktop VO stub returns actionable guidance instead of cryptic CDN error.
	stubMsg := command.Message{
		Chat:            msg.Chat,
		Sender:          msg.Sender,
		QuotedMessageID: "vo-old",
		QuotedViewOnce:  true,
	}
	replies = nil
	if err := revealViewOnceCmd(ctx, stubMsg, nil, replyFn); err != nil {
		t.Fatalf("revealViewOnceCmd stripped stub: %v", err)
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "stripped") {
		t.Fatalf("expected stripped stub explanation, got %+v", replies)
	}

	// Verify WhatsApp companion-withheld VO reports unavailable: view_once accurately.
	unavailMsg := command.Message{
		Chat:                      msg.Chat,
		Sender:                    msg.Sender,
		QuotedMessageID:           "vo-withheld",
		QuotedViewOnce:            true,
		QuotedViewOnceUnavailable: true,
	}
	replies = nil
	if err := revealViewOnceCmd(ctx, unavailMsg, nil, replyFn); err != nil {
		t.Fatalf("revealViewOnceCmd unavailable stub: %v", err)
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "unavailable: view_once") {
		t.Fatalf("expected unavailable: view_once explanation, got %+v", replies)
	}
}

func TestPrivacyHereScopingAndLegacyCleanup(t *testing.T) {
	privacy.Default().ResetForTest()
	t.Cleanup(privacy.Default().ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()

	var replies []command.Reply
	replyFn := func(_ context.Context, r command.Reply) error {
		replies = append(replies, r)
		return nil
	}

	groupA := command.Message{Chat: "1203630001@g.us", Group: true, ModerationStore: store}
	groupB := command.Message{Chat: "1203630002@g.us", Group: true, ModerationStore: store}
	groupC := command.Message{Chat: "1203630003@g.us", Group: true, ModerationStore: store}

	// Simulate legacy global target pointing to Group A, then run /autovv here in Group A.
	if _, err := privacy.Default().SetAutoVVTarget(ctx, store, groupA.Chat); err != nil {
		t.Fatalf("seed legacy AutoVVTarget: %v", err)
	}
	if err := autoVVCmd(ctx, groupA, []string{"here"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd here groupA: %v", err)
	}
	if got := privacy.Default().Config().AutoVVTarget; got != "off" {
		t.Fatalf("expected legacy global target matching Group A cleared to off, got %q", got)
	}
	if got := privacy.Default().ResolveAutoVVTarget(groupA.Chat); got != groupA.Chat {
		t.Fatalf("expected Group A scoped target %q, got %q", groupA.Chat, got)
	}
	if got := privacy.Default().ResolveAutoVVTarget(groupB.Chat); got != "off" {
		t.Fatalf("expected Group B isolated (off), got %q", got)
	}

	// Status in Group A vs Group B.
	replies = nil
	if err := autoVVCmd(ctx, groupA, nil, replyFn); err != nil {
		t.Fatalf("autoVVCmd status groupA: %v", err)
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "> *This Chat:* ON (here)") {
		t.Fatalf("expected ON (here) status in Group A, got %+v", replies)
	}
	replies = nil
	if err := autoVVCmd(ctx, groupB, nil, replyFn); err != nil {
		t.Fatalf("autoVVCmd status groupB: %v", err)
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "> *This Chat:* OFF") {
		t.Fatalf("expected OFF status in Group B, got %+v", replies)
	}

	// Enable Group B as well, plus global owner mode; /autovv off in Group A removes only Group A.
	if err := autoVVCmd(ctx, groupB, []string{"here"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd here groupB: %v", err)
	}
	if err := autoVVCmd(ctx, groupC, []string{"owner"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd owner: %v", err)
	}
	if err := autoVVCmd(ctx, groupA, []string{"off"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd off groupA: %v", err)
	}
	if privacy.Default().IsAutoVVChatEnabled(groupA.Chat) {
		t.Fatal("expected Group A removed from scoped chats")
	}
	if !privacy.Default().IsAutoVVChatEnabled(groupB.Chat) {
		t.Fatal("expected Group B still scoped")
	}
	if got := privacy.Default().Config().AutoVVTarget; got != "owner" {
		t.Fatalf("expected global owner preserved when disabling scoped Group A, got %q", got)
	}

	// /autovv off in unscoped Group C turns global off while preserving Group B scoped.
	if err := autoVVCmd(ctx, groupC, []string{"off"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd off groupC: %v", err)
	}
	if got := privacy.Default().Config().AutoVVTarget; got != "off" {
		t.Fatalf("expected global off, got %q", got)
	}
	if !privacy.Default().IsAutoVVChatEnabled(groupB.Chat) {
		t.Fatal("expected Group B still scoped after disabling global")
	}

	// /autovv off all clears global and all scoped chats.
	if err := autoVVCmd(ctx, groupC, []string{"owner"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd owner again: %v", err)
	}
	if err := autoVVCmd(ctx, groupA, []string{"off", "all"}, replyFn); err != nil {
		t.Fatalf("autoVVCmd off all: %v", err)
	}
	cfg := privacy.Default().Config()
	if cfg.AutoVVTarget != "off" || len(cfg.AutoVVChats) != 0 {
		t.Fatalf("expected off all to clear global and scoped chats, got %+v", cfg)
	}
}
