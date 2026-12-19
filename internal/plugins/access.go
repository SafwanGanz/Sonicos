package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

func init() {
	for _, cmd := range []command.Command{
		{
			Name:        "mode",
			Category:    "Control",
			Description: "View or switch bot access mode: !mode [public|private]",
			Permission:  string(command.PermSudo),
			Handler:     modeCmd,
		},
		{
			Name:        "private",
			Category:    "Control",
			Description: "Switch bot to private mode (bot account, owners, and sudo numbers only)",
			Permission:  string(command.PermOwner),
			Handler:     privateModeCmd,
		},
		{
			Name:        "public",
			Category:    "Control",
			Description: "Switch bot to public mode (everyone can use commands)",
			Permission:  string(command.PermOwner),
			Handler:     publicModeCmd,
		},
		{
			Name:        "sudo",
			Category:    "Control",
			Description: "Manage sudo numbers: !sudo [list|add|del] <number|@mention|reply>",
			Permission:  string(command.PermSudo),
			Handler:     sudoCmd,
		},
		{
			Name:        "bot",
			Category:    "Control",
			Description: "Control bot access per chat/group: !bot <on|off|private|public|status|groups|list> [number|jid]",
			Permission:  string(command.PermSudo),
			Handler:     botToggleCmd,
		},
		{
			Name:        "botstatus",
			Aliases:     []string{"groupstatus", "gstatus", "groups"},
			Category:    "Control",
			Description: "Show bot ON/OFF & public/private status across all groups: !botstatus [public|private|on|off|search]",
			Permission:  string(command.PermSudo),
			Handler:     botGroupStatusCmd,
		},
		{
			Name:        "getjid",
			Aliases:     []string{"jids", "groupjids"},
			Category:    "Control",
			Description: "List all joined groups with names and JIDs (and current chat JID): !getjid [search]",
			Permission:  string(command.PermSudo),
			Handler:     getJIDCmd,
		},
		{
			Name:        "toggle",
			Aliases:     []string{"enablecmd", "disablecmd"},
			Category:    "Group (Admins)",
			Description: "Enable or disable a specific command in this group: !toggle <cmd> [on|off] | !toggle list",
			Handler:     toggleCommandCmd,
		},
	} {
		command.Register(cmd)
	}
}

func modeCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if len(args) == 0 || strings.EqualFold(strings.TrimSpace(args[0]), "status") {
		cur := strings.ToUpper(owner.Mode())
		desc := "Everyone can use the bot."
		if owner.IsPrivate() {
			desc = "Only the bot account, owners, and sudo numbers can control the bot."
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"*BOT ACCESS MODE*\n%s\n\n> *Mode:* %s\n> *Info:* %s\n> *Owners:* %d  ·  *Sudo Numbers:* %d",
				helpMenuRule, cur, desc, len(owner.List()), len(owner.SudoList()),
			),
		})
	}

	targetMode, ok := owner.NormalizeMode(args[0])
	if !ok {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Usage: `%smode [public|private]`", botPrefix()),
		})
	}
	if !owner.IsController(msg.FromMe, msg.Sender, msg.SenderAlt) {
		return reply(ctx, command.Reply{Text: "Only the bot owner can change the bot mode."})
	}
	return setBotMode(ctx, msg, targetMode, reply)
}

func privateModeCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return setBotMode(ctx, msg, owner.ModePrivate, reply)
}

func publicModeCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return setBotMode(ctx, msg, owner.ModePublic, reply)
}

func setBotMode(ctx context.Context, msg command.Message, targetMode string, reply command.ReplyFunc) error {
	norm, ok := owner.NormalizeMode(targetMode)
	if !ok {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%smode [public|private]`", botPrefix())})
	}
	if msg.ModerationStore != nil {
		if err := msg.ModerationStore.SetBotSetting(ctx, "bot_mode", norm); err != nil {
			slog.Error("persist bot mode", "mode", norm, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't save bot mode setting right now."})
		}
	}
	owner.SetMode(norm)
	if norm == owner.ModePrivate {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("🔒 Bot switched to *PRIVATE* mode.\nOnly the bot account, owners, and *%d* sudo number(s) can control the bot.", len(owner.SudoList())),
		})
	}
	return reply(ctx, command.Reply{
		Text: "🌐 Bot switched to *PUBLIC* mode.\nEveryone can use commands (unless disabled in a specific group or DM).",
	})
}

func sudoCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	action := "list"
	if len(args) > 0 {
		action = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch action {
	case "list", "ls", "status":
		return replySudoList(ctx, reply)
	case "add":
		if !owner.IsController(msg.FromMe, msg.Sender, msg.SenderAlt) {
			return reply(ctx, command.Reply{Text: "Only the bot owner can add sudo numbers."})
		}
		targets := resolveSudoTargets(ctx, msg, args[1:])
		if len(targets) == 0 {
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("Pass a phone number, @mention, or reply to someone: `%ssudo add <number>`", botPrefix()),
			})
		}
		prev := owner.DynamicSudoList()
		var added []string
		var already []string
		for _, t := range targets {
			if ok, _ := owner.AddDynamicSudo(t); ok {
				added = append(added, t)
			} else {
				already = append(already, t)
			}
		}
		if len(added) > 0 && msg.ModerationStore != nil {
			if err := persistDynamicSudos(ctx, msg.ModerationStore, owner.DynamicSudoList()); err != nil {
				owner.SetDynamicSudo(prev)
				slog.Error("persist sudo numbers", "error", err)
				return reply(ctx, command.Reply{Text: "Couldn't save sudo list right now."})
			}
		}
		var b strings.Builder
		if len(added) > 0 {
			fmt.Fprintf(&b, "✅ Added sudo number(s): `%s`", strings.Join(added, "`, `"))
		}
		if len(already) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "ℹ️ Already in sudo list: `%s`", strings.Join(already, "`, `"))
		}
		return reply(ctx, command.Reply{Text: b.String()})

	case "del", "delete", "remove", "rm":
		if !owner.IsController(msg.FromMe, msg.Sender, msg.SenderAlt) {
			return reply(ctx, command.Reply{Text: "Only the bot owner can remove sudo numbers."})
		}
		targets := resolveSudoTargets(ctx, msg, args[1:])
		if len(targets) == 0 {
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("Pass a phone number, @mention, or reply to someone: `%ssudo del <number>`", botPrefix()),
			})
		}
		prev := owner.DynamicSudoList()
		var removed []string
		var envOnly []string
		var missing []string
		for _, t := range targets {
			ok, isEnv, _ := owner.RemoveDynamicSudo(t)
			switch {
			case ok:
				removed = append(removed, t)
			case isEnv:
				envOnly = append(envOnly, t)
			default:
				missing = append(missing, t)
			}
		}
		if len(removed) > 0 && msg.ModerationStore != nil {
			if err := persistDynamicSudos(ctx, msg.ModerationStore, owner.DynamicSudoList()); err != nil {
				owner.SetDynamicSudo(prev)
				slog.Error("persist sudo removal", "error", err)
				return reply(ctx, command.Reply{Text: "Couldn't update sudo list right now."})
			}
		}
		var b strings.Builder
		if len(removed) > 0 {
			fmt.Fprintf(&b, "🗑️ Removed sudo number(s): `%s`", strings.Join(removed, "`, `"))
		}
		if len(envOnly) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "⚠️ Configured via `BOT_SUDO` env var (remove there): `%s`", strings.Join(envOnly, "`, `"))
		}
		if len(missing) > 0 {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "Not found in sudo list: `%s`", strings.Join(missing, "`, `"))
		}
		return reply(ctx, command.Reply{Text: b.String()})

	default:
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Usage: `%ssudo [list|add|del] <number|@mention|reply>`", botPrefix()),
		})
	}
}

func replySudoList(ctx context.Context, reply command.ReplyFunc) error {
	owners := owner.List()
	envSudos := owner.EnvSudoList()
	dynSudos := owner.DynamicSudoList()

	envSet := make(map[string]struct{}, len(envSudos))
	for _, n := range envSudos {
		envSet[n] = struct{}{}
	}

	var b strings.Builder
	b.WriteString("*SUDO & OWNER ACCESS*\n")
	b.WriteString(helpMenuRule + "\n\n")
	fmt.Fprintf(&b, "> *Mode:* %s\n", strings.ToUpper(owner.Mode()))

	b.WriteString("\n── *Owners (Full Control)* ──\n")
	b.WriteString("> • Bot Account (`FromMe`)\n")
	for _, o := range owners {
		fmt.Fprintf(&b, "> • `%s`\n", o)
	}

	allSudos := owner.SudoList()
	fmt.Fprintf(&b, "\n── *Sudo Numbers (%d)* ──\n", len(allSudos))
	if len(allSudos) == 0 {
		b.WriteString("> _None configured._\n")
	} else {
		for _, s := range allSudos {
			tag := ""
			if _, isEnv := envSet[s]; isEnv {
				inDyn := false
				for _, d := range dynSudos {
					if d == s {
						inDyn = true
						break
					}
				}
				if !inDyn {
					tag = " _(env)_"
				}
			}
			fmt.Fprintf(&b, "> • `%s`%s\n", s, tag)
		}
	}
	fmt.Fprintf(&b, "\n_Run `%ssudo add <number>` or `%ssudo del <number>`_", botPrefix(), botPrefix())
	return reply(ctx, command.Reply{Text: b.String()})
}

func persistDynamicSudos(ctx context.Context, store command.ModerationStore, list []string) error {
	if list == nil {
		list = []string{}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return store.SetBotSetting(ctx, "sudo_numbers", string(raw))
}

// resolveSudoTargets extracts normalized phone numbers/IDs from mentions, quoted
// sender, or text arguments, translating group @lid entries to phone numbers
// when GroupService metadata has a matching PhoneNumber.
func resolveSudoTargets(ctx context.Context, msg command.Message, args []string) []string {
	rawTargets := resolveTargets(msg, args)
	if len(rawTargets) == 0 {
		return nil
	}

	var lidToPN map[string]string
	if msg.Group && msg.GroupService != nil {
		needLookup := false
		for _, t := range rawTargets {
			if strings.Contains(strings.ToLower(t), "@lid") {
				needLookup = true
				break
			}
		}
		if needLookup {
			if info, err := msg.GroupService.GetInfo(ctx, msg.Chat); err == nil {
				lidToPN = make(map[string]string, len(info.Participants))
				for _, p := range info.Participants {
					if p.LID != "" && p.PhoneNumber != "" {
						lidToPN[owner.Normalize(p.LID)] = owner.Normalize(p.PhoneNumber)
					} else if p.LID != "" && p.JID != "" && !strings.Contains(strings.ToLower(p.JID), "@lid") {
						lidToPN[owner.Normalize(p.LID)] = owner.Normalize(p.JID)
					}
				}
			}
		}
	}

	seen := make(map[string]struct{}, len(rawTargets))
	out := make([]string, 0, len(rawTargets))
	for _, t := range rawTargets {
		norm := owner.Normalize(t)
		if norm == "" {
			continue
		}
		if strings.Contains(strings.ToLower(t), "@lid") && lidToPN != nil {
			if pn, ok := lidToPN[norm]; ok && pn != "" {
				norm = pn
			}
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func botToggleCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Bot configuration storage is unavailable right now."})
	}

	action := "status"
	if len(args) > 0 {
		action = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch action {
	case "status":
		if len(args) > 1 {
			sub := strings.ToLower(strings.TrimSpace(args[1]))
			if sub == "all" || sub == "groups" {
				return botGroupStatusCmd(ctx, msg, nil, reply)
			}
			return botGroupStatusCmd(ctx, msg, args[1:], reply)
		}
		enabled := true
		sudoOnly := false
		for _, chatKey := range currentChatKeys(msg) {
			if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, chatKey); err == nil {
				if !cfg.BotEnabled {
					enabled = false
				}
				if cfg.SudoOnly {
					sudoOnly = true
				}
			}
		}
		scope := "DM"
		if msg.Group {
			scope = "Group"
		}
		accessHere := "Public (Everyone)"
		if sudoOnly {
			accessHere = "Owner & Sudo Only (Private)"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"*BOT CHAT STATUS*\n%s\n\n> *Chat Type:* %s\n> *Bot Here:* %s\n> *Access Here:* %s\n> *Global Mode:* %s\n\n_Run `%sbotstatus` to see all groups (public, private, on, off)._",
				helpMenuRule, scope, boolLabel(enabled, "ON", "OFF"), accessHere, strings.ToUpper(owner.Mode()), botPrefix(),
			),
		})

	case "groups", "all":
		return botGroupStatusCmd(ctx, msg, args[1:], reply)

	case "list", "disabled", "private-list":
		disabledChats, err := msg.ModerationStore.ListDisabledChats(ctx)
		if err != nil {
			slog.Error("list disabled chats", "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't load disabled chats right now."})
		}
		privateChats, err := msg.ModerationStore.ListPrivateChats(ctx)
		if err != nil {
			slog.Error("list private chats", "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't load private chats right now."})
		}
		if len(disabledChats) == 0 && len(privateChats) == 0 {
			return reply(ctx, command.Reply{Text: "The bot is currently enabled and public in all groups and DMs."})
		}
		var b strings.Builder
		if len(disabledChats) > 0 {
			groups, dms := splitChatsWithLabels(ctx, msg, disabledChats)
			fmt.Fprintf(&b, "*DISABLED CHATS (%d)*\n%s\n", len(disabledChats), helpMenuRule)
			if len(groups) > 0 {
				fmt.Fprintf(&b, "\n── *Groups (%d)* ──\n%s\n", len(groups), strings.Join(groups, "\n"))
			}
			if len(dms) > 0 {
				fmt.Fprintf(&b, "\n── *DMs (%d)* ──\n%s\n", len(dms), strings.Join(dms, "\n"))
			}
		}
		if len(privateChats) > 0 {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			groups, dms := splitChatsWithLabels(ctx, msg, privateChats)
			fmt.Fprintf(&b, "*PRIVATE CHATS — OWNER & SUDO ONLY (%d)*\n%s\n", len(privateChats), helpMenuRule)
			if len(groups) > 0 {
				fmt.Fprintf(&b, "\n── *Groups (%d)* ──\n%s\n", len(groups), strings.Join(groups, "\n"))
			}
			if len(dms) > 0 {
				fmt.Fprintf(&b, "\n── *DMs (%d)* ──\n%s\n", len(dms), strings.Join(dms, "\n"))
			}
		}
		fmt.Fprintf(&b, "\n_Run `%sbot on <target>` or `%sbot public <target>` to restore_", botPrefix(), botPrefix())
		return reply(ctx, command.Reply{Text: b.String()})

	case "on", "enable":
		if len(args) > 1 {
			targets := resolveChatTargets(ctx, msg, args[1:])
			if len(targets) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sbot on [number|group-jid]`", botPrefix())})
			}
			for _, target := range targets {
				if err := msg.ModerationStore.SetGroupConfigField(ctx, target, "bot_enabled", "1"); err != nil {
					slog.Error("enable target chat", "target", target, "error", err)
					return reply(ctx, command.Reply{Text: "Couldn't re-enable that chat right now."})
				}
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("🔊 Bot turned *ON* for `%s`.", strings.Join(targets, "`, `")),
			})
		}

		for _, chatKey := range currentChatKeys(msg) {
			if err := msg.ModerationStore.SetGroupConfigField(ctx, chatKey, "bot_enabled", "1"); err != nil {
				slog.Error("enable current chat", "chat", chatKey, "error", err)
				return reply(ctx, command.Reply{Text: "Couldn't turn the bot on here right now."})
			}
		}
		return reply(ctx, command.Reply{Text: "🔊 Bot turned *ON* for this chat."})

	case "off", "disable":
		if len(args) > 1 {
			targets := resolveChatTargets(ctx, msg, args[1:])
			if len(targets) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sbot off [number|group-jid]`", botPrefix())})
			}
			for _, target := range targets {
				if err := msg.ModerationStore.SetGroupConfigField(ctx, target, "bot_enabled", "0"); err != nil {
					slog.Error("disable target chat", "target", target, "error", err)
					return reply(ctx, command.Reply{Text: "Couldn't disable that chat right now."})
				}
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("🔇 Bot turned *OFF* for `%s`.\nRun `%sbot on <target>` to re-enable.", strings.Join(targets, "`, `"), botPrefix()),
			})
		}

		targetKey := canonicalChatKey(msg)
		if targetKey == "" {
			return reply(ctx, command.Reply{Text: "Could not determine the chat identifier."})
		}
		if err := msg.ModerationStore.SetGroupConfigField(ctx, targetKey, "bot_enabled", "0"); err != nil {
			slog.Error("disable current chat", "chat", targetKey, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't turn the bot off here right now."})
		}
		label := "DM"
		if msg.Group {
			label = "group"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("🔇 Bot turned *OFF* for this %s.\nSend `%sbot on` here whenever you want to re-enable it.", label, botPrefix()),
		})

	case "private", "sudoonly", "sudo", "owneronly":
		if len(args) > 1 {
			targets := resolveChatTargets(ctx, msg, args[1:])
			if len(targets) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sbot private [number|group-jid]`", botPrefix())})
			}
			for _, target := range targets {
				if err := msg.ModerationStore.SetGroupConfigField(ctx, target, "sudo_only", "1"); err != nil {
					slog.Error("set private target chat", "target", target, "error", err)
					return reply(ctx, command.Reply{Text: "Couldn't set private mode for that chat right now."})
				}
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("🔒 Bot set to *PRIVATE (Owner & Sudo only)* for `%s`.\nRun `%sbot public <target>` to restore normal access.", strings.Join(targets, "`, `"), botPrefix()),
			})
		}

		targetKey := canonicalChatKey(msg)
		if targetKey == "" {
			return reply(ctx, command.Reply{Text: "Could not determine the chat identifier."})
		}
		if err := msg.ModerationStore.SetGroupConfigField(ctx, targetKey, "sudo_only", "1"); err != nil {
			slog.Error("set private current chat", "chat", targetKey, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't set private mode here right now."})
		}
		label := "DM"
		if msg.Group {
			label = "group"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("🔒 Bot set to *PRIVATE (Owner & Sudo only)* for this %s.\nOnly the bot account, owners, and sudo users can use the bot here.\nSend `%sbot public` here to restore normal access.", label, botPrefix()),
		})

	case "public", "open", "everyone":
		if len(args) > 1 {
			targets := resolveChatTargets(ctx, msg, args[1:])
			if len(targets) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sbot public [number|group-jid]`", botPrefix())})
			}
			for _, target := range targets {
				if err := msg.ModerationStore.SetGroupConfigField(ctx, target, "sudo_only", "0"); err != nil {
					slog.Error("set public target chat", "target", target, "error", err)
					return reply(ctx, command.Reply{Text: "Couldn't restore public access for that chat right now."})
				}
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("🌐 Bot set to *PUBLIC* for `%s`.", strings.Join(targets, "`, `")),
			})
		}

		for _, chatKey := range currentChatKeys(msg) {
			if err := msg.ModerationStore.SetGroupConfigField(ctx, chatKey, "sudo_only", "0"); err != nil {
				slog.Error("set public current chat", "chat", chatKey, "error", err)
				return reply(ctx, command.Reply{Text: "Couldn't restore public access here right now."})
			}
		}
		return reply(ctx, command.Reply{Text: "🌐 Bot set to *PUBLIC* for this chat.\nEveryone can use the bot here again."})

	default:
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Usage: `%sbot <on|off|private|public|status|groups|list> [number|group-jid]`", botPrefix()),
		})
	}
}

type groupStatusEntry struct {
	jid      string
	name     string
	disabled bool
	private  bool
	isHere   bool
}

func botGroupStatusCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	disabledSet, privateSet, specialDMCount, err := loadChatAccessSets(ctx, msg.ModerationStore)
	if err != nil {
		slog.Error("load chat access sets for botstatus", "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load group status settings right now."})
	}

	groups, liveUnavailable := loadGroupsForStatus(ctx, msg, disabledSet, privateSet)
	currentKey := strings.ToLower(strings.TrimSpace(canonicalChatKey(msg)))

	rawFilter := strings.TrimSpace(strings.Join(args, " "))
	filterLow := strings.ToLower(rawFilter)
	filterMode := ""
	switch filterLow {
	case "", "all", "groups":
		filterMode = "all"
	case "public":
		filterMode = "public"
	case "private":
		filterMode = "private"
	case "on", "enabled":
		filterMode = "on"
	case "off", "disabled":
		filterMode = "off"
	default:
		filterMode = "search"
	}

	var allEntries []groupStatusEntry
	var publicCount, privateCount, offCount int
	for _, g := range groups {
		jid := strings.TrimSpace(g.JID)
		key := strings.ToLower(jid)
		_, off := disabledSet[key]
		_, priv := privateSet[key]
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = "Unnamed Group"
		}
		entry := groupStatusEntry{
			jid:      jid,
			name:     name,
			disabled: off,
			private:  priv,
			isHere:   currentKey != "" && key == currentKey,
		}
		switch {
		case off:
			offCount++
		case priv:
			privateCount++
		default:
			publicCount++
		}
		allEntries = append(allEntries, entry)
	}

	var pubLines, privLines, offLines []string
	var privOnlyLines []string
	shown := 0
	for _, e := range allEntries {
		if filterMode == "search" {
			if !strings.Contains(strings.ToLower(e.name), filterLow) && !strings.Contains(strings.ToLower(e.jid), filterLow) {
				continue
			}
		}
		switch filterMode {
		case "public":
			if !e.disabled && !e.private {
				pubLines = append(pubLines, formatGroupStatusLine(e, ""))
				shown++
			}
		case "private":
			if e.private {
				tag := ""
				if e.disabled {
					tag = " [OFF]"
				}
				privOnlyLines = append(privOnlyLines, formatGroupStatusLine(e, tag))
				shown++
			}
		case "on":
			if !e.disabled {
				if e.private {
					privLines = append(privLines, formatGroupStatusLine(e, ""))
				} else {
					pubLines = append(pubLines, formatGroupStatusLine(e, ""))
				}
				shown++
			}
		case "off":
			if e.disabled {
				tag := ""
				if e.private {
					tag = " [PRIVATE]"
				}
				offLines = append(offLines, formatGroupStatusLine(e, tag))
				shown++
			}
		default:
			switch {
			case e.disabled:
				tag := ""
				if e.private {
					tag = " [PRIVATE]"
				}
				offLines = append(offLines, formatGroupStatusLine(e, tag))
			case e.private:
				privLines = append(privLines, formatGroupStatusLine(e, ""))
			default:
				pubLines = append(pubLines, formatGroupStatusLine(e, ""))
			}
			shown++
		}
	}

	var b strings.Builder
	total := len(allEntries)
	if filterMode == "all" {
		fmt.Fprintf(&b, "*BOT GROUP STATUS (%d Groups)*\n%s\n\n", total, helpMenuRule)
	} else {
		fmt.Fprintf(&b, "*BOT GROUP STATUS — %s (%d/%d)*\n%s\n\n", strings.ToUpper(rawFilter), shown, total, helpMenuRule)
	}

	if owner.IsPrivate() {
		b.WriteString("> *Global Mode:* PRIVATE ⚠️ _(overrides public groups)_\n")
	} else {
		b.WriteString("> *Global Mode:* PUBLIC\n")
	}
	fmt.Fprintf(&b, "> *Summary:* 🟢 %d Public  ·  🔒 %d Private  ·  🔇 %d Off\n", publicCount, privateCount, offCount)

	if liveUnavailable {
		b.WriteString("\n_Note: Live joined-group listing is unavailable; showing saved disabled/private groups only._\n")
	}

	switch {
	case total == 0:
		b.WriteString("\n_The bot is not in any groups yet._\n")
	case shown == 0:
		fmt.Fprintf(&b, "\n_No groups matched filter %q._\n", rawFilter)
	default:
		if filterMode == "private" {
			appendGroupStatusSection(&b, fmt.Sprintf("🔒 PRIVATE (%d)", len(privOnlyLines)), privOnlyLines)
		} else {
			pubHeader := fmt.Sprintf("🟢 ON · PUBLIC (%d)", len(pubLines))
			if owner.IsPrivate() && len(pubLines) > 0 {
				pubHeader += " _(overridden by Global PRIVATE)_"
			}
			appendGroupStatusSection(&b, pubHeader, pubLines)
			appendGroupStatusSection(&b, fmt.Sprintf("🔒 ON · PRIVATE (%d)", len(privLines)), privLines)
			appendGroupStatusSection(&b, fmt.Sprintf("🔇 OFF (%d)", len(offLines)), offLines)
		}
	}

	p := botPrefix()
	if specialDMCount > 0 {
		fmt.Fprintf(&b, "\n_Also: %d disabled/private DM(s) — run `%sbot list` to view._", specialDMCount, p)
	}
	fmt.Fprintf(&b, "\n_Manage: `%sbot on|off|public|private <jid>` · Filter: `%sbotstatus public|private|on|off`_", p, p)
	return reply(ctx, command.Reply{Text: b.String()})
}

func loadChatAccessSets(ctx context.Context, store command.ModerationStore) (disabledSet, privateSet map[string]struct{}, specialDMCount int, err error) {
	disabledSet = make(map[string]struct{})
	privateSet = make(map[string]struct{})
	if store == nil {
		return disabledSet, privateSet, 0, nil
	}
	disabled, err := store.ListDisabledChats(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	privates, err := store.ListPrivateChats(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	specialDMs := make(map[string]struct{})
	for _, jid := range disabled {
		key := strings.ToLower(strings.TrimSpace(jid))
		if key == "" {
			continue
		}
		disabledSet[key] = struct{}{}
		if !strings.HasSuffix(key, "@g.us") {
			specialDMs[key] = struct{}{}
		}
	}
	for _, jid := range privates {
		key := strings.ToLower(strings.TrimSpace(jid))
		if key == "" {
			continue
		}
		privateSet[key] = struct{}{}
		if !strings.HasSuffix(key, "@g.us") {
			specialDMs[key] = struct{}{}
		}
	}
	return disabledSet, privateSet, len(specialDMs), nil
}

func loadGroupsForStatus(ctx context.Context, msg command.Message, disabledSet, privateSet map[string]struct{}) (groups []command.GroupInfo, liveUnavailable bool) {
	if msg.GroupService != nil {
		joined, err := msg.GroupService.ListJoined(ctx)
		if err == nil {
			sort.Slice(joined, func(i, j int) bool {
				ni := strings.ToLower(strings.TrimSpace(joined[i].Name))
				nj := strings.ToLower(strings.TrimSpace(joined[j].Name))
				if ni != nj {
					return ni < nj
				}
				return joined[i].JID < joined[j].JID
			})
			return joined, false
		}
		slog.Error("list joined groups for botstatus", "error", err)
	}

	known := make(map[string]struct{})
	for key := range disabledSet {
		if strings.HasSuffix(key, "@g.us") {
			known[key] = struct{}{}
		}
	}
	for key := range privateSet {
		if strings.HasSuffix(key, "@g.us") {
			known[key] = struct{}{}
		}
	}
	out := make([]command.GroupInfo, 0, len(known))
	for key := range known {
		out = append(out, command.GroupInfo{JID: key})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JID < out[j].JID })
	return out, true
}

func formatGroupStatusLine(e groupStatusEntry, extraTag string) string {
	hereTag := ""
	if e.isHere {
		hereTag = " _(this chat)_"
	}
	return fmt.Sprintf("> • *%s*%s%s — `%s`", e.name, extraTag, hereTag, e.jid)
}

func appendGroupStatusSection(b *strings.Builder, heading string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "\n── *%s* ──\n%s\n", heading, strings.Join(lines, "\n"))
}

func splitChatsWithLabels(ctx context.Context, msg command.Message, chats []string) (groups, dms []string) {
	for _, jid := range chats {
		if strings.HasSuffix(strings.ToLower(jid), "@g.us") {
			label := jid
			if msg.GroupService != nil {
				if info, err := msg.GroupService.GetInfo(ctx, jid); err == nil && strings.TrimSpace(info.Name) != "" {
					label = fmt.Sprintf("%s (`%s`)", info.Name, jid)
				}
			}
			groups = append(groups, "> • "+label)
		} else {
			dms = append(dms, fmt.Sprintf("> • `%s`", jid))
		}
	}
	return groups, dms
}

func currentChatKeys(msg command.Message) []string {
	var keys []string
	if c := strings.TrimSpace(msg.Chat); c != "" {
		keys = append(keys, c)
	}
	if alt := strings.TrimSpace(msg.ChatAlt); alt != "" && alt != msg.Chat {
		keys = append(keys, alt)
	}
	return keys
}

func canonicalChatKey(msg command.Message) string {
	chat := strings.TrimSpace(msg.Chat)
	alt := strings.TrimSpace(msg.ChatAlt)
	if !msg.Group {
		if strings.HasSuffix(strings.ToLower(chat), "@s.whatsapp.net") {
			return chat
		}
		if strings.HasSuffix(strings.ToLower(alt), "@s.whatsapp.net") {
			return alt
		}
		if alt != "" {
			return alt
		}
	}
	return chat
}

func resolveChatTargets(ctx context.Context, msg command.Message, args []string) []string {
	var raw []string
	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" || strings.HasPrefix(a, "@") {
			continue
		}
		raw = append(raw, a)
	}
	if len(raw) == 0 {
		for _, num := range resolveSudoTargets(ctx, msg, nil) {
			raw = append(raw, num)
		}
	}

	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		jid := NormalizeChatTarget(item)
		if jid == "" {
			continue
		}
		if _, dup := seen[jid]; dup {
			continue
		}
		seen[jid] = struct{}{}
		out = append(out, jid)
	}
	return out
}

// NormalizeChatTarget converts a phone number or JID into a canonical WhatsApp chat JID.
func NormalizeChatTarget(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "@") {
		if idx := strings.Index(raw, ":"); idx >= 0 {
			if at := strings.Index(raw, "@"); at > idx {
				raw = raw[:idx] + raw[at:]
			}
		}
		return strings.ToLower(raw)
	}
	norm := owner.Normalize(raw)
	if norm == "" {
		return ""
	}
	return norm + "@s.whatsapp.net"
}

func getJIDCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	currentJID := canonicalChatKey(msg)
	if currentJID == "" {
		currentJID = strings.TrimSpace(msg.Chat)
	}

	if msg.GroupService == nil {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("*CHAT JID*\n%s\n\n> *This Chat:* `%s`\n\n_Group listing is unavailable right now._", helpMenuRule, currentJID),
		})
	}

	groups, err := msg.GroupService.ListJoined(ctx)
	if err != nil {
		slog.Error("list joined groups for getjid", "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load joined groups right now. Try again."})
	}

	disabledSet := make(map[string]struct{})
	privateSet := make(map[string]struct{})
	if msg.ModerationStore != nil {
		if disabled, err := msg.ModerationStore.ListDisabledChats(ctx); err == nil {
			for _, jid := range disabled {
				disabledSet[strings.ToLower(strings.TrimSpace(jid))] = struct{}{}
			}
		}
		if privates, err := msg.ModerationStore.ListPrivateChats(ctx); err == nil {
			for _, jid := range privates {
				privateSet[strings.ToLower(strings.TrimSpace(jid))] = struct{}{}
			}
		}
	}

	sort.Slice(groups, func(i, j int) bool {
		ni := strings.ToLower(strings.TrimSpace(groups[i].Name))
		nj := strings.ToLower(strings.TrimSpace(groups[j].Name))
		if ni != nj {
			return ni < nj
		}
		return groups[i].JID < groups[j].JID
	})

	query := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	filtered := make([]command.GroupInfo, 0, len(groups))
	for _, g := range groups {
		if query == "" ||
			strings.Contains(strings.ToLower(g.Name), query) ||
			strings.Contains(strings.ToLower(g.JID), query) {
			filtered = append(filtered, g)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "*JOINED GROUPS & JIDS (%d)*\n%s\n\n", len(filtered), helpMenuRule)
	if currentJID != "" {
		fmt.Fprintf(&b, "> *This Chat:* `%s`\n\n", currentJID)
	}

	if len(groups) == 0 {
		b.WriteString("_The bot is not in any groups yet._")
		return reply(ctx, command.Reply{Text: b.String()})
	}
	if len(filtered) == 0 {
		fmt.Fprintf(&b, "_No joined groups matched %q._", strings.TrimSpace(strings.Join(args, " ")))
		return reply(ctx, command.Reply{Text: b.String()})
	}

	for i, g := range filtered {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = "Unnamed Group"
		}
		key := strings.ToLower(strings.TrimSpace(g.JID))
		badge := ""
		if _, off := disabledSet[key]; off {
			badge += " [OFF]"
		}
		if _, priv := privateSet[key]; priv {
			badge += " [PRIVATE]"
		}
		fmt.Fprintf(&b, "%d. *%s* (%d members)%s\n   `%s`\n", i+1, name, len(g.Participants), badge, g.JID)
	}
	fmt.Fprintf(&b, "\n_Tip: `%sbot off|on <jid>` or `%sbot private|public <jid>` to manage any group._", botPrefix(), botPrefix())
	return reply(ctx, command.Reply{Text: b.String()})
}

func toggleCommandCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Command toggle storage is unavailable right now."})
	}
	p := botPrefix()
	cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load group command settings."})
	}

	if len(args) == 0 || strings.EqualFold(args[0], "list") || strings.EqualFold(args[0], "status") {
		if len(cfg.DisabledCommands) == 0 {
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("> *Commands:* All enabled in this group\n> *Toggle:* %stoggle <command> [on|off]", p),
			})
		}
		sorted := append([]string(nil), cfg.DisabledCommands...)
		sort.Strings(sorted)
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("> *Disabled Commands (%d):* `%s`\n> *Re-enable:* %stoggle <cmd> on", len(sorted), strings.Join(sorted, "`, `"), p),
		})
	}

	rawCmd := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(args[0]), p))
	if p != "!" {
		rawCmd = strings.TrimPrefix(rawCmd, "!")
	}
	resolved := rawCmd
	if reg, regErr := command.Default(); regErr == nil {
		if cmd, ok := reg.Lookup(rawCmd); ok {
			resolved = cmd.Name
		} else {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Unknown command %q.", rawCmd)})
		}
	}

	switch resolved {
	case "bot", "toggle", "mode", "sudo", "private", "public", "botstatus":
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Command `%s%s` cannot be disabled so admins can't get locked out.", p, resolved)})
	}

	currentlyDisabled := false
	for _, item := range cfg.DisabledCommands {
		if strings.EqualFold(item, resolved) {
			currentlyDisabled = true
			break
		}
	}

	enable := currentlyDisabled
	if len(args) > 1 {
		parsed, ok := parseOnOff(args[1])
		if !ok {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%stoggle %s [on|off]`", p, resolved)})
		}
		enable = parsed
	}

	var updated []string
	for _, item := range cfg.DisabledCommands {
		if !strings.EqualFold(item, resolved) {
			updated = append(updated, item)
		}
	}
	if !enable {
		updated = append(updated, resolved)
	}
	sort.Strings(updated)

	rawJSON, err := json.Marshal(updated)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't encode disabled commands."})
	}
	if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "disabled_commands", string(rawJSON)); err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't save disabled command setting."})
	}
	if enable {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Enabled command `%s%s` in this group.", p, resolved)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("🚫 Disabled command `%s%s` in this group.", p, resolved)})
}
