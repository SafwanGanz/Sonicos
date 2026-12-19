package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
)

func init() {
	for _, cmd := range []command.Command{
		{
			Name:        "antidelete",
			Aliases:     []string{"antidel", "antirevoke"},
			Category:    "Control",
			Description: "Recover deleted messages & media: !antidelete [off|owner|chat|here|<jid>|status]",
			Permission:  string(command.PermSudo),
			Handler:     antiDeleteCmd,
		},
		{
			Name:        "antiedit",
			Aliases:     []string{"antied", "edittrack"},
			Category:    "Control",
			Description: "Capture edited message diffs: !antiedit [off|owner|chat|here|<jid>|status]",
			Permission:  string(command.PermSudo),
			Handler:     antiEditCmd,
		},
		{
			Name:        "anticall",
			Aliases:     []string{"nocall", "rejectcalls"},
			Category:    "Control",
			Description: "Auto-reject incoming calls: !anticall [on|off|status|msg <text>|clearmsg]",
			Permission:  string(command.PermSudo),
			Handler:     antiCallCmd,
		},
		{
			Name:        "privacy",
			Aliases:     []string{"waprivacy"},
			Category:    "Control",
			Description: "View or update WhatsApp account privacy settings: !privacy [setting value]",
			Permission:  string(command.PermOwner),
			Handler:     accountPrivacyCmd,
		},
		{
			Name:        "autovv",
			Aliases:     []string{"autoviewonce"},
			Category:    "Control",
			Description: "Automatically capture incoming view-once media: !autovv [off|owner|here|<jid>|status]",
			Permission:  string(command.PermSudo),
			Handler:     autoVVCmd,
		},
		{
			Name:        "vv",
			Aliases:     []string{"viewonce", "reveal"},
			Category:    "Utilities",
			Description: "Reveal a replied view-once image, video, or audio message",
			Permission:  string(command.PermSudo),
			Handler:     revealViewOnceCmd,
		},
		{
			Name:        "autostatus",
			Aliases:     []string{"statusbot", "autosv"},
			Category:    "Control",
			Description: "Auto-view and optionally react to WhatsApp statuses: !autostatus [view on|off | like on|off | emojis ...]",
			Permission:  string(command.PermSudo),
			Handler:     autoStatusCmd,
		},
	} {
		command.Register(cmd)
	}
}

type privacyTargetSpec struct {
	icon           string
	label          string
	cmdName        string
	targetsHint    string
	allowChat      bool
	extraStatus    func(mgr *privacy.Manager) string
	getGlobal      func(cfg privacy.Config) string
	setGlobal      func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, target string) (string, error)
	getScopedChats func(cfg privacy.Config) []string
	isChatEnabled  func(mgr *privacy.Manager, chatIDs ...string) bool
	enableChat     func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) error
	disableChat    func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) (bool, error)
	clearChats     func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore) error
}

func antiDeleteCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handlePrivacyTargetCmd(ctx, msg, args, reply, privacyTargetSpec{
		icon:        "🗑️",
		label:       "Anti-Delete",
		cmdName:     "antidelete",
		targetsHint: "here · off · off all · owner · chat · <jid>",
		allowChat:   true,
		extraStatus: func(mgr *privacy.Manager) string {
			return fmt.Sprintf("Cached Messages in RAM: *%d*\n", mgr.Cache().Len())
		},
		getGlobal: func(cfg privacy.Config) string { return cfg.AntiDeleteTarget },
		setGlobal: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, target string) (string, error) {
			return mgr.SetAntiDeleteTarget(ctx, store, target)
		},
		getScopedChats: func(cfg privacy.Config) []string { return cfg.AntiDeleteChats },
		isChatEnabled:  func(mgr *privacy.Manager, chatIDs ...string) bool { return mgr.IsAntiDeleteChatEnabled(chatIDs...) },
		enableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) error {
			return mgr.EnableAntiDeleteChat(ctx, store, chatIDs...)
		},
		disableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) (bool, error) {
			return mgr.DisableAntiDeleteChat(ctx, store, chatIDs...)
		},
		clearChats: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore) error {
			return mgr.ClearAntiDeleteChats(ctx, store)
		},
	})
}

func antiEditCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handlePrivacyTargetCmd(ctx, msg, args, reply, privacyTargetSpec{
		icon:        "✏️",
		label:       "Anti-Edit",
		cmdName:     "antiedit",
		targetsHint: "here · off · off all · owner · chat · <jid>",
		allowChat:   true,
		extraStatus: func(mgr *privacy.Manager) string {
			return fmt.Sprintf("Cached Messages in RAM: *%d*\n", mgr.Cache().Len())
		},
		getGlobal: func(cfg privacy.Config) string { return cfg.AntiEditTarget },
		setGlobal: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, target string) (string, error) {
			return mgr.SetAntiEditTarget(ctx, store, target)
		},
		getScopedChats: func(cfg privacy.Config) []string { return cfg.AntiEditChats },
		isChatEnabled:  func(mgr *privacy.Manager, chatIDs ...string) bool { return mgr.IsAntiEditChatEnabled(chatIDs...) },
		enableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) error {
			return mgr.EnableAntiEditChat(ctx, store, chatIDs...)
		},
		disableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) (bool, error) {
			return mgr.DisableAntiEditChat(ctx, store, chatIDs...)
		},
		clearChats: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore) error {
			return mgr.ClearAntiEditChats(ctx, store)
		},
	})
}

func antiCallCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	mgr := privacy.Default()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		cfg := mgr.Config()
		replyMsg := cfg.AntiCallMessage
		if replyMsg == "" {
			replyMsg = "_none_"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"📵 *Anti-Call Protection*\n> *Status:* %s\n> *Auto-Reply:* %s\n\nUsage:\n• `%[3]santicall on|off`\n• `%[3]santicall msg <text>`\n• `%[3]santicall clearmsg`",
				boolLabel(cfg.AntiCallEnabled, "ON", "OFF"), replyMsg, p,
			),
		})
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true", "1":
		if err := mgr.SetAntiCallEnabled(ctx, msg.ModerationStore, true); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Anti-Call setting."})
		}
		return reply(ctx, command.Reply{Text: "📵 Anti-Call protection turned *ON* (incoming calls will be rejected)."})
	case "off", "disable", "false", "0":
		if err := mgr.SetAntiCallEnabled(ctx, msg.ModerationStore, false); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Anti-Call setting."})
		}
		return reply(ctx, command.Reply{Text: "📵 Anti-Call protection turned *OFF*."})
	case "msg", "reply", "message":
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santicall msg <auto-reply text>`", p)})
		}
		if err := mgr.SetAntiCallMessage(ctx, msg.ModerationStore, text); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Anti-Call message."})
		}
		return reply(ctx, command.Reply{Text: "✅ Anti-Call auto-reply message saved."})
	case "clearmsg", "resetmsg":
		if err := mgr.SetAntiCallMessage(ctx, msg.ModerationStore, ""); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to clear Anti-Call message."})
		}
		return reply(ctx, command.Reply{Text: "🧹 Anti-Call auto-reply message cleared."})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santicall <on|off|status|msg <text>|clearmsg>`", p)})
	}
}

func accountPrivacyCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if msg.AccountService == nil {
		return reply(ctx, command.Reply{Text: "WhatsApp account privacy service is unavailable."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		settings, err := msg.AccountService.GetPrivacySettings(ctx)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't fetch WhatsApp privacy settings: %v", err)})
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"🔒 *WhatsApp Account Privacy*\n"+
					"> *lastseen:* %s\n"+
					"> *online:* %s\n"+
					"> *pp:* %s\n"+
					"> *status:* %s\n"+
					"> *groupadd:* %s\n"+
					"> *calls:* %s\n"+
					"> *readreceipts:* %s\n\n"+
					"Update: `%sprivacy <setting> <value>`\n"+
					"_Values: all | contacts | contact_blacklist | none (online: all|match_last_seen, calls: all|known, readreceipts: all|none)_",
				settings["lastseen"], settings["online"], settings["pp"], settings["status"],
				settings["groupadd"], settings["calls"], settings["readreceipts"], p,
			),
		})
	}
	if len(args) < 2 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sprivacy <lastseen|online|pp|status|groupadd|calls|readreceipts> <value>`", p)})
	}
	updated, err := msg.AccountService.SetPrivacySetting(ctx, args[0], args[1])
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
	}
	key := strings.ToLower(strings.TrimSpace(args[0]))
	return reply(ctx, command.Reply{
		Text: fmt.Sprintf("🔒 Updated `%s` -> *%s*", key, updated[key]),
	})
}

func autoVVCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handlePrivacyTargetCmd(ctx, msg, args, reply, privacyTargetSpec{
		icon:        "👁️",
		label:       "Auto View-Once",
		cmdName:     "autovv",
		targetsHint: "here · off · off all · owner · <jid>",
		allowChat:   false,
		getGlobal:   func(cfg privacy.Config) string { return cfg.AutoVVTarget },
		setGlobal: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, target string) (string, error) {
			return mgr.SetAutoVVTarget(ctx, store, target)
		},
		getScopedChats: func(cfg privacy.Config) []string { return cfg.AutoVVChats },
		isChatEnabled:  func(mgr *privacy.Manager, chatIDs ...string) bool { return mgr.IsAutoVVChatEnabled(chatIDs...) },
		enableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) error {
			return mgr.EnableAutoVVChat(ctx, store, chatIDs...)
		},
		disableChat: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore, chatIDs ...string) (bool, error) {
			return mgr.DisableAutoVVChat(ctx, store, chatIDs...)
		},
		clearChats: func(mgr *privacy.Manager, ctx context.Context, store command.ModerationStore) error {
			return mgr.ClearAutoVVChats(ctx, store)
		},
	})
}

func handlePrivacyTargetCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, spec privacyTargetSpec) error {
	p := botPrefix()
	mgr := privacy.Default()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		cfg := mgr.Config()
		thisChat := boolLabel(spec.isChatEnabled(mgr, msg.Chat, msg.ChatAlt), "ON (here)", "OFF")
		global := spec.getGlobal(cfg)
		if global == "" {
			global = "off"
		}
		extra := ""
		if spec.extraStatus != nil {
			extra = spec.extraStatus(mgr)
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"%s *%s*\n> *This Chat:* %s\n> *Global:* %s  ·  *Scoped Chats:* %d\n%sUsage: `%s%s <%s>`",
				spec.icon, spec.label, thisChat, global, len(spec.getScopedChats(cfg)), extra, p, spec.cmdName, spec.targetsHint,
			),
		})
	}

	arg0 := strings.TrimSpace(args[0])
	if strings.EqualFold(arg0, "here") {
		if err := spec.enableChat(mgr, ctx, msg.ModerationStore, msg.Chat, msg.ChatAlt); err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
		}
		cfg := mgr.Config()
		global := spec.getGlobal(cfg)
		if matchesChatTarget(global, msg.Chat, msg.ChatAlt) {
			if _, err := spec.setGlobal(mgr, ctx, msg.ModerationStore, "off"); err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
			}
			global = "off"
		}
		note := ""
		if global != "" && global != "off" {
			note = fmt.Sprintf("\nℹ️ Global mode (`%s`) is still active for other chats — run `%s%s off all` to disable everywhere.", global, p, spec.cmdName)
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("%s %s enabled for *this chat only* (`%s`).%s", spec.icon, spec.label, msg.Chat, note),
		})
	}

	if isOffToken(arg0) {
		if len(args) > 1 && strings.EqualFold(strings.TrimSpace(args[1]), "all") {
			if _, err := spec.setGlobal(mgr, ctx, msg.ModerationStore, "off"); err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
			}
			if err := spec.clearChats(mgr, ctx, msg.ModerationStore); err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("%s %s turned *OFF* everywhere (global + all scoped chats).", spec.icon, spec.label),
			})
		}

		removed, err := spec.disableChat(mgr, ctx, msg.ModerationStore, msg.Chat, msg.ChatAlt)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
		}
		cfg := mgr.Config()
		global := spec.getGlobal(cfg)
		clearedLegacyGlobal := false
		if matchesChatTarget(global, msg.Chat, msg.ChatAlt) {
			if _, err := spec.setGlobal(mgr, ctx, msg.ModerationStore, "off"); err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
			}
			global = "off"
			clearedLegacyGlobal = true
		}
		if removed || clearedLegacyGlobal {
			note := ""
			if global != "" && global != "off" {
				note = fmt.Sprintf("\nℹ️ Global mode (`%s`) is still active for other chats — run `%s%s off all` to clear everywhere.", global, p, spec.cmdName)
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("%s %s turned *OFF* for *this chat*.%s", spec.icon, spec.label, note),
			})
		}

		if _, err := spec.setGlobal(mgr, ctx, msg.ModerationStore, "off"); err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
		}
		if len(spec.getScopedChats(mgr.Config())) > 0 {
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("%s %s global mode turned *OFF* (scoped chats unchanged — run `%s%s off all` to clear all).", spec.icon, spec.label, p, spec.cmdName),
			})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("%s %s turned *OFF*.", spec.icon, spec.label)})
	}

	target := arg0
	if !strings.EqualFold(target, "owner") && !(spec.allowChat && strings.EqualFold(target, "chat")) {
		if norm := NormalizeChatTarget(target); norm != "" {
			target = norm
		}
	}
	saved, err := spec.setGlobal(mgr, ctx, msg.ModerationStore, target)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
	}
	return reply(ctx, command.Reply{
		Text: fmt.Sprintf("%s %s global destination -> `%s`.", spec.icon, spec.label, saved),
	})
}

func matchesChatTarget(target string, chatIDs ...string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	for _, id := range chatIDs {
		if id = strings.TrimSpace(id); id != "" && target == id {
			return true
		}
	}
	return false
}

func isOffToken(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "disable", "disabled", "false", "0":
		return true
	default:
		return false
	}
}

func revealViewOnceCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	src := msg.QuotedMedia
	if src == nil && msg.IsViewOnce {
		src = msg.MediaSource
	}
	if src == nil {
		if msg.QuotedViewOnce {
			if txt := strings.TrimSpace(msg.QuotedText); txt != "" {
				return reply(ctx, command.Reply{Text: "👁️ *View-Once Revealed*\n\n" + txt})
			}
			if msg.QuotedViewOnceUnavailable {
				return reply(ctx, command.Reply{Text: "WhatsApp withheld this view-once media from the bot's linked companion session (`unavailable: view_once`) and stripped its media keys from the quote, so WhatsApp's servers never delivered the media to decrypt."})
			}
			return reply(ctx, command.Reply{Text: "This view-once quote had its media keys stripped by WhatsApp (common when replying from Desktop), and the original message wasn't seen live by the bot while online."})
		}
		if msg.IsViewOnce {
			return reply(ctx, command.Reply{Text: "This view-once message had its media keys stripped or withheld by WhatsApp, so there is no downloadable media to reveal."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Reply to a view-once photo, video, or audio message with `%svv`.", botPrefix())})
	}
	att, err := src.Download(ctx)
	if err != nil || len(att.Data) == 0 {
		slog.Warn("vv: view-once download failed", "chat", msg.Chat, "quoted_id", msg.QuotedMessageID, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't download that view-once media (it may have already been opened/purged on WhatsApp servers, or its keys expired)."})
	}

	caption := "👁️ *View-Once Revealed*"
	if msg.QuotedText != "" {
		caption += "\n" + msg.QuotedText
	}
	switch att.Kind {
	case command.MediaImage:
		return reply(ctx, command.Reply{
			Image: &command.ImageReply{
				Data:     att.Data,
				MIMEType: att.MIMEType,
				Caption:  caption,
			},
		})
	case command.MediaVideo:
		return reply(ctx, command.Reply{
			Video: &command.VideoReply{
				Data:    att.Data,
				Caption: caption,
			},
		})
	case command.MediaAudio:
		return reply(ctx, command.Reply{
			Audio: &command.AudioReply{
				Data:     att.Data,
				MIMEType: att.MIMEType,
				PTT:      strings.Contains(strings.ToLower(att.MIMEType), "ogg") || strings.Contains(strings.ToLower(att.MIMEType), "opus"),
			},
		})
	default:
		return reply(ctx, command.Reply{Text: "Replied message does not contain image, video, or audio media."})
	}
}

func autoStatusCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	mgr := privacy.Default()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		cfg := mgr.Config()
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"👀 *Auto-Status Automation*\n"+
					"> *View Statuses:* %s\n"+
					"> *Like Reactions:* %s\n"+
					"> *Emojis:* %s\n\n"+
					"Usage:\n"+
					"• `%[4]sautostatus view on|off`\n"+
					"• `%[4]sautostatus like on|off`\n"+
					"• `%[4]sautostatus emojis ❤️ 🔥 👏`\n"+
					"• `%[4]sautostatus off`",
				boolLabel(cfg.AutoStatusView, "ON", "OFF"),
				boolLabel(cfg.AutoStatusLike, "ON", "OFF"),
				strings.Join(cfg.AutoStatusEmojis, " "),
				p,
			),
		})
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable":
		if err := mgr.SetAutoStatusView(ctx, msg.ModerationStore, true); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Auto-Status view setting."})
		}
		return reply(ctx, command.Reply{Text: "👀 Auto-Status viewing turned *ON* (paced 2-6s delay)."})
	case "off", "disable":
		if err := mgr.SetAutoStatusView(ctx, msg.ModerationStore, false); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to update Auto-Status setting."})
		}
		if err := mgr.SetAutoStatusLike(ctx, msg.ModerationStore, false); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to update Auto-Status like setting."})
		}
		return reply(ctx, command.Reply{Text: "👀 Auto-Status view and likes turned *OFF*."})
	case "view":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus view <on|off>`", p)})
		}
		enable, ok := parseOnOff(args[1])
		if !ok {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus view <on|off>`", p)})
		}
		if err := mgr.SetAutoStatusView(ctx, msg.ModerationStore, enable); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Auto-Status view setting."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("👀 Auto-Status viewing turned *%s*.", boolLabel(enable, "ON", "OFF"))})
	case "like", "react":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus like <on|off>`", p)})
		}
		enable, ok := parseOnOff(args[1])
		if !ok {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus like <on|off>`", p)})
		}
		if err := mgr.SetAutoStatusLike(ctx, msg.ModerationStore, enable); err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save Auto-Status like setting."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❤️ Auto-Status reactions turned *%s*.", boolLabel(enable, "ON", "OFF"))})
	case "emoji", "emojis":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus emojis ❤️ 🔥 👏`", p)})
		}
		emojis := privacy.ParseEmojiList(strings.Join(args[1:], " "))
		saved, err := mgr.SetAutoStatusEmojis(ctx, msg.ModerationStore, emojis)
		if err != nil {
			return reply(ctx, command.Reply{Text: "Failed to save status emojis."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Auto-Status reaction pool: %s", strings.Join(saved, " "))})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sautostatus <status|view on|off|like on|off|emojis ...|off>`", p)})
	}
}
