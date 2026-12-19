package plugins

import (
	"context"
	"fmt"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

const helpStyleKey = "help_style"

func init() {
	command.Register(command.Command{
		Name: "helpstyle", Category: "Control", ReplySection: "HELP STYLE",
		Description: "Select the bot-wide help format: helpstyle classic|interactive",
		Permission:  string(command.PermOwner), Handler: helpStyleCmd,
	})
}

func currentHelpStyle(ctx context.Context, msg command.Message) (string, error) {
	if msg.ModerationStore != nil {
		style, _, err := msg.ModerationStore.GetBotSetting(ctx, helpStyleKey)
		if err != nil {
			return "", err
		}
		if style == "classic" {
			return style, nil
		}
	}
	return "interactive", nil
}

func helpStyleCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	send := func(body string) error { return reply(ctx, command.Reply{Text: body}) }
	usage := fmt.Sprintf("> *Classic:* %shelpstyle classic\n> *Interactive:* %shelpstyle interactive", botPrefix(), botPrefix())
	if len(args) == 0 || (len(args) == 1 && strings.EqualFold(args[0], "status")) {
		style, err := currentHelpStyle(ctx, msg)
		if err != nil {
			return send("Couldn’t read the saved help format.")
		}
		return send(fmt.Sprintf("> *Help format:* %s\n%s", style, usage))
	}
	style := strings.ToLower(args[0])
	if len(args) != 1 || (style != "classic" && style != "interactive") {
		return send(usage)
	}
	if msg.ModerationStore == nil {
		return send("Help settings storage is unavailable.")
	}
	if err := msg.ModerationStore.SetBotSetting(ctx, helpStyleKey, style); err != nil {
		return send("Couldn’t save the help format.")
	}
	return send(fmt.Sprintf("> *Help format:* %s\n> *Applies to:* All chats\n> *Preview:* %shelp", style, botPrefix()))
}
