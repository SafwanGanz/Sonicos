package plugins

import (
	"context"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func init() {
	command.Register(command.Command{Name: "auto", Category: "Group (Admins)", Permission: string(command.PermGroupAdmin), Description: "Build keyword replies and recurring announcements. Use !auto for examples.", ReplySection: "GROUP AUTOMATIONS", Handler: automationCmd})
}

// Reuse the existing durable FAQ and reminder engines, including their validation.
func automationCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	usage := commandSection("Create", guideRow(p, "auto when rules | Be respectful", "Reply to a keyword"), guideRow(p, "auto every 7d Weekly check-in", "Schedule a message")) + "\n\n" + commandSection("Manage", guideRow(p, "auto replies", "List keyword replies"), guideRow(p, "auto schedules", "List schedules"), guideRow(p, "auto remove reply <id>", "Remove a reply"), guideRow(p, "auto remove schedule <id>", "Remove a schedule"))
	if len(args) == 0 {
		return sendCommandMenu(ctx, msg, usage, reply)
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Automation storage is unavailable."})
	}
	target := "faq"
	var forwarded []string
	switch strings.ToLower(args[0]) {
	case "when":
		key, response, ok := strings.Cut(strings.Join(args[1:], " "), "|")
		if !ok || strings.TrimSpace(key) == "" || strings.TrimSpace(response) == "" {
			return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(p, "auto when rules | Be respectful", "Reply to a keyword"))})
		}
		forwarded = append([]string{"add"}, args[1:]...)
	case "every":
		if len(args) < 3 {
			return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(p, "auto every 7d Weekly check-in", "Schedule a message at least 10 minutes apart"))})
		}
		target = "remind"
		forwarded = args
	case "schedules":
		target = "remind"
		forwarded = []string{"list"}
	case "replies":
		forwarded = []string{"list"}
	case "remove":
		if len(args) == 3 {
			switch args[1] {
			case "reply":
				forwarded = []string{"del", args[2]}
			case "schedule":
				target = "remind"
				forwarded = []string{"cancel", args[2]}
			}
		}
	}
	if len(forwarded) == 0 {
		return sendCommandMenu(ctx, msg, usage, reply)
	}
	cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat)
	if err != nil {
		return err
	}
	for _, name := range cfg.DisabledCommands {
		if name == target {
			return reply(ctx, command.Reply{Text: "That automation is disabled in this group."})
		}
	}
	if target == "remind" {
		return remindCmd(ctx, msg, forwarded, reply)
	}
	return faqCmd(ctx, msg, forwarded, reply)
}
