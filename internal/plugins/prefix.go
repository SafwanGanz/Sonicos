package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/SafwanGanz/Sonicos/internal/commands"
)

func init() {
	command.Register(command.Command{
		Name:         "setprefix",
		ReplySection: "COMMAND PREFIX",
		Aliases:      []string{"prefix", "changeprefix"},
		Category:     "Control",
		Description:  "Change or turn off the bot command prefix: setprefix <symbol|off>",
		Permission:   string(command.PermOwner),
		Hidden:       true,
		Handler:      setPrefixCmd,
	})
}

func setPrefixCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	cur := command.CurrentPrefix()
	if len(args) == 0 || strings.EqualFold(strings.TrimSpace(args[0]), "status") {
		curLabel := cur
		sample := cur + "ping"
		if cur == "" {
			curLabel = "OFF (no prefix)"
			sample = "ping"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"> *Prefix:* %s  ·  *Example:* %s\n> *Change:* %ssetprefix <new> (1–3 characters, no spaces)\n> *Disable:* %ssetprefix off",
				curLabel, sample, cur, cur,
			),
		})
	}

	next, ok := command.NormalizePrefixInput(strings.Join(args, " "))
	if !ok {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Invalid prefix. Use 1–3 characters with no spaces (e.g. `%ssetprefix .`), or `%ssetprefix off` to disable the prefix.", cur, cur),
		})
	}

	if msg.ModerationStore != nil {
		if err := msg.ModerationStore.SetBotSetting(ctx, "bot_prefix", next); err != nil {
			slog.Error("persist bot prefix", "prefix", next, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't save the new prefix right now."})
		}
	}

	command.SetCurrentPrefix(next)

	if next == "" {
		return reply(ctx, command.Reply{
			Text: "> *Prefix:* OFF\n> *Examples:* ping · help\n> *Restore:* setprefix !",
		})
	}
	return reply(ctx, command.Reply{
		Text: fmt.Sprintf("> *Prefix:* %s\n> *Examples:* %sping · %shelp\n> *Disable:* %ssetprefix off", next, next, next, next),
	})
}
