package plugins

import (
	"context"
	"log/slog"
	"slices"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
)

func init() { command.Watch(watchRules) }
func watchRules(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	store, ok := msg.ModerationStore.(automation.Store)
	if !ok || !msg.Group || msg.FromMe || msg.Text == "" || msg.IsViewOnce {
		return nil
	}
	cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat)
	if err != nil || !cfg.BotEnabled || slices.Contains(cfg.DisabledCommands, "auto") {
		return nil
	}
	rules, err := store.Rules(ctx, msg.Chat)
	if err != nil {
		slog.Warn("read automation rules", "error", err)
		return nil
	}
	sample := automation.Sample{Text: msg.Text, Sender: msg.SenderName, Mention: msg.BotMentioned, Reply: msg.QuotedMessageID != ""}
	for _, rule := range rules {
		if !rule.Match(sample) {
			continue
		}
		claimed, err := store.ClaimRule(ctx, rule, time.Now().Unix())
		if err != nil {
			slog.Warn("claim automation", "error", err)
			continue
		}
		if claimed {
			return reply(ctx, command.Reply{Text: rule.Render(sample)})
		}
	}
	return nil
}
