package whatsapp

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"google.golang.org/protobuf/proto"
)

func (b *Bot) dispatchRules(ctx context.Context) {
	store, ok := b.moderation.(automation.Store)
	if !ok {
		return
	}
	now := time.Now().Unix()
	rules, err := store.DueRules(ctx, now)
	if err != nil {
		slog.Warn("read scheduled rules", "error", err)
		return
	}
	for _, r := range rules {
		cfg, err := b.moderation.GetGroupConfig(ctx, r.Group)
		if err != nil {
			continue
		}
		chat, err := types.ParseJID(r.Group)
		if err != nil || chat.Server != types.GroupServer {
			continue
		}
		claimed, err := store.ClaimRule(ctx, r, now)
		if err != nil || !claimed || !cfg.BotEnabled || slices.Contains(cfg.DisabledCommands, "auto") {
			continue
		}
		send, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err = b.client.SendMessage(send, chat, &waE2E.Message{Conversation: proto.String(r.Text)})
		cancel()
		if err != nil {
			slog.Warn("scheduled automation delivery failed", "rule", r.ID, "error", err)
		}
	}
}
