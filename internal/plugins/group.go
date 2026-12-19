package plugins

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/shared"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func init() {
	for _, cmd := range []command.Command{

		{Name: "groupinfo", Aliases: []string{"ginfo", "gi"}, Category: "Group (Members)", Description: "Show group metadata and settings", Handler: groupInfo},
		{Name: "admins", Aliases: []string{"staff"}, Category: "Group (Members)", Description: "List and mention all group admins", Handler: listAdmins},

		{Name: "add", Category: "Group (Admins)", Description: "Add member(s) by phone number", Handler: addMembers},
		{Name: "addmode", Category: "Group (Admins)", Description: "Set who can add members: admins or all", Handler: setMemberAddMode},
		{Name: "approval", Category: "Group (Admins)", Description: "Toggle join approval mode: on or off", Handler: setJoinApproval},
		{Name: "approve", Category: "Group (Admins)", Description: "Approve pending join request(s): all, @mention, or number", Handler: approveJoinRequests},
		{Name: "del", Aliases: []string{"delete"}, Category: "Group (Admins)", Description: "Delete the quoted message", Handler: deleteQuotedMessage},
		{Name: "demote", Category: "Group (Admins)", Description: "Demote admin(s) to member", Handler: demoteMembers},
		{Name: "ephemeral", Aliases: []string{"disappear"}, Category: "Group (Admins)", Description: "Set disappearing messages: off, 24h, 7d, or 90d", Handler: setEphemeral},
		{Name: "hidetag", Aliases: []string{"ht"}, Category: "Group (Admins)", Description: "Send a message mentioning all members without listing tags", Handler: hideTag},
		{Name: "kick", Aliases: []string{"remove", "ban"}, Category: "Group (Admins)", Description: "Remove mentioned, quoted, or numbered member(s)", Handler: kickMembers},
		{Name: "leave", Category: "Group (Admins)", Description: "Make the bot leave this group", Handler: leaveGroup},
		{Name: "link", Aliases: []string{"invite"}, Category: "Group (Admins)", Description: "Get the group invite link", Handler: getInviteLink},
		{Name: "lock", Category: "Group (Admins)", Description: "Restrict editing group info to admins only", Handler: lockGroup},
		{Name: "mute", Category: "Group (Admins)", Description: "Mute group (or schedule): !mute [duration | in <duration> | cancel]", Handler: muteGroup},
		{Name: "pin", Aliases: []string{"pinmsg"}, Category: "Group (Admins)", Description: "Pin a replied message in chat: !pin [24h|7d|30d]", Handler: pinMessageCmd},
		{Name: "unpin", Aliases: []string{"unpinmsg"}, Category: "Group (Admins)", Description: "Unpin a replied pinned message", Handler: unpinMessageCmd},
		{Name: "poll", Aliases: []string{"createpoll"}, Category: "Group (Members)", Description: "Create a poll: !poll Question | Option 1 | Option 2 [--multi]", Handler: pollCmd},
		{Name: "joingc", Aliases: []string{"joingroup", "joinlink"}, Category: "Control", Description: "Join a WhatsApp group by invite link or code", Permission: string(command.PermSudo), Handler: joinGroupCmd},
		{Name: "fullpp", Aliases: []string{"setbotpp", "botpp"}, Category: "Control", Description: "Set full uncropped bot (or group) profile photo: !fullpp [group]", Permission: string(command.PermOwner), Handler: fullPPCmd},
		{Name: "promote", Category: "Group (Admins)", Description: "Promote member(s) to group admin", Handler: promoteMembers},
		{Name: "reject", Category: "Group (Admins)", Description: "Reject pending join request(s): all, @mention, or number", Handler: rejectJoinRequests},
		{Name: "requests", Category: "Group (Admins)", Description: "List pending group join requests", Handler: listJoinRequests},
		{Name: "revokelink", Aliases: []string{"resetlink"}, Category: "Group (Admins)", Description: "Reset and show a new group invite link", Handler: resetInviteLink},
		{Name: "goodbye", Aliases: []string{"farewell"}, Category: "Group (Admins)", Description: "Configure farewell messages: status, on, off, test, set, reset", Handler: setGoodbye},
		{Name: "restrict", Aliases: []string{"limit", "restrictmsg"}, Category: "Group (Admins)", Description: "Automatically delete selected message types from one group member", Handler: deleteRestrictedCmd},
		{Name: "unrestrict", Category: "Group (Admins)", Description: "Clear a member's message restrictions by mention or reply", Handler: unrestrictCmd},
		{Name: "setdesc", Category: "Group (Admins)", Description: "Change the group description", Handler: setGroupDesc},
		{Name: "setname", Category: "Group (Admins)", Description: "Change the group name", Handler: setGroupName},
		{Name: "setpp", Category: "Group (Admins)", Description: "Set the group photo from an attached or quoted image", Handler: setGroupPhoto},
		{Name: "tagall", Aliases: []string{"everyone"}, Category: "Group (Admins)", Description: "Mention all group members", Handler: tagAll},
		{Name: "unlock", Category: "Group (Admins)", Description: "Allow all members to edit group info", Handler: unlockGroup},
		{Name: "unmute", Category: "Group (Admins)", Description: "Allow all members to send messages", Handler: unmuteGroup},
		{Name: "welcome", Category: "Group (Admins)", Description: "Configure welcome card & messages: status, on, off, test, set, reset, theme, bg, autodelete", Handler: setWelcome},
	} {
		command.Register(cmd)
	}
}

func requireGroup(ctx context.Context, msg command.Message, reply command.ReplyFunc) (command.GroupInfo, bool, error) {
	if !msg.Group {
		return command.GroupInfo{}, false, reply(ctx, command.Reply{Text: "This command can only be used in a group."})
	}
	if msg.GroupService == nil {
		return command.GroupInfo{}, false, reply(ctx, command.Reply{Text: "Group management is unavailable right now."})
	}
	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		slog.Error("fetch group info", "chat", msg.Chat, "error", err)
		return command.GroupInfo{}, false, reply(ctx, command.Reply{Text: "Couldn't load group info. Try again."})
	}
	return info, true, nil
}

func requireGroupAdmin(ctx context.Context, msg command.Message, reply command.ReplyFunc, requireBotAdmin bool) (command.GroupInfo, bool, error) {
	info, ok, err := requireGroup(ctx, msg, reply)
	if !ok || err != nil {
		return command.GroupInfo{}, false, err
	}
	if !owner.IsAuthorized(msg.FromMe, msg.Sender, msg.SenderAlt) &&
		!isParticipantAdmin(info, msg.Sender) &&
		!isParticipantAdmin(info, msg.SenderAlt) {
		return command.GroupInfo{}, false, reply(ctx, command.Reply{Text: "Only group admins can use this command."})
	}
	if requireBotAdmin && (info.BotJID != "" || info.BotLID != "") && !isBotAdmin(info) {
		return command.GroupInfo{}, false, reply(ctx, command.Reply{Text: "I need to be a group admin to do that."})
	}
	return info, true, nil
}

func isBotAdmin(info command.GroupInfo) bool {
	if info.BotJID != "" && isParticipantAdmin(info, info.BotJID) {
		return true
	}
	if info.BotLID != "" && isParticipantAdmin(info, info.BotLID) {
		return true
	}
	return false
}
func isParticipantAdmin(info command.GroupInfo, jid string) bool {
	user := jidUser(jid)
	if user == "" {
		return false
	}
	for _, p := range info.Participants {
		if jidUser(p.JID) == user ||
			(p.LID != "" && jidUser(p.LID) == user) ||
			(p.PhoneNumber != "" && jidUser(p.PhoneNumber) == user) {
			return p.IsAdmin || p.IsSuperAdmin
		}
	}
	return false
}

func jidUser(jid string) string {
	jid = strings.TrimSpace(jid)
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	return jid
}

func resolveTargets(msg command.Message, args []string) []string {
	seen := make(map[string]struct{})
	var targets []string
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		key := jidUser(t)
		if key == "" {
			key = t
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, t)
	}
	for _, jid := range msg.MentionedJIDs {
		add(jid)
	}
	if len(targets) == 0 && msg.QuotedSender != "" {
		add(msg.QuotedSender)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "@") {
			continue
		}
		add(arg)
	}
	return targets
}

func groupInfo(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroup(ctx, msg, reply)
	if !ok || err != nil {
		return err
	}
	admins := 0
	for _, p := range info.Participants {
		if p.IsAdmin || p.IsSuperAdmin {
			admins++
		}
	}

	var mentions []string
	if info.Owner != "" {
		mentions = append(mentions, info.Owner)
	}

	var activeShields []string
	var welcomeOn, goodbyeOn bool
	var themeMode string
	if msg.ModerationStore != nil {
		if shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat); err == nil {
			if shields.AntiLoud {
				activeShields = append(activeShields, "Anti-Loud")
			}
			if shields.AntiLink {
				activeShields = append(activeShields, "Anti-Link")
			}
			if shields.AntiSpam {
				activeShields = append(activeShields, "Anti-Spam")
			}
			if shields.AntiStickerFlood {
				activeShields = append(activeShields, "Sticker Flood")
			}
			if shields.AntiRaid {
				activeShields = append(activeShields, "Anti-Raid")
			}
		}
		if ws, err := msg.ModerationStore.GetWelcomeSettings(ctx, msg.Chat); err == nil {
			welcomeOn = ws.Enabled
		}
		if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil {
			goodbyeOn = cfg.GoodbyeEnabled
			themeMode = cfg.WelcomeTheme
		}
	}

	var cardCap strings.Builder
	fmt.Fprintf(&cardCap, "*%s*\n%s\n\n", info.Name, helpMenuRule)
	cardCap.WriteString("── *Details* ──\n")
	if info.Owner != "" {
		fmt.Fprintf(&cardCap, "> *Owner:* @%s\n", jidUser(info.Owner))
	}
	fmt.Fprintf(&cardCap, "> *Add Members:* %s  ·  *Disappearing:* %s\n",
		boolLabel(info.MemberAddAll, "Everyone", "Admins only"),
		formatEphemeral(info.EphemeralSec))
	if topic := strings.TrimSpace(info.Topic); topic != "" {
		cardCap.WriteString("\n── *Description* ──\n")
		for _, ln := range strings.Split(topic, "\n") {
			fmt.Fprintf(&cardCap, "> %s\n", strings.TrimRight(ln, "\r"))
		}
	}

	var fallbackCap strings.Builder
	fmt.Fprintf(&fallbackCap, "*%s* — _%d Members · %d Admins_\n%s\n\n", info.Name, len(info.Participants), admins, helpMenuRule)
	fallbackCap.WriteString("── *Group Settings* ──\n")
	if info.Owner != "" {
		fmt.Fprintf(&fallbackCap, "> *Owner:* @%s\n", jidUser(info.Owner))
	}
	fmt.Fprintf(&fallbackCap, "> *Messages:* %s  ·  *Edit Info:* %s\n",
		boolLabel(info.Announce, "Admins only", "Everyone"),
		boolLabel(info.Locked, "Admins only", "Everyone"))
	fmt.Fprintf(&fallbackCap, "> *Approval:* %s  ·  *Add:* %s\n",
		boolLabel(info.Approval, "On", "Off"),
		boolLabel(info.MemberAddAll, "Everyone", "Admins only"))
	fmt.Fprintf(&fallbackCap, "> *Disappearing:* %s\n", formatEphemeral(info.EphemeralSec))
	if len(activeShields) > 0 {
		fmt.Fprintf(&fallbackCap, "> *Shields:* %s\n", strings.Join(activeShields, " · "))
	}
	if topic := strings.TrimSpace(info.Topic); topic != "" {
		fallbackCap.WriteString("\n── *Description* ──\n")
		for _, ln := range strings.Split(topic, "\n") {
			fmt.Fprintf(&fallbackCap, "> %s\n", strings.TrimRight(ln, "\r"))
		}
	}

	var groupIcon image.Image
	if msg.ProfileLookup != nil {
		groupIcon = msg.ProfileLookup.FetchGroupIcon(ctx, msg.Chat)
	}

	if release, slotErr := shared.AcquireRenderSlot(ctx); slotErr == nil {
		jpegData, thumbData, w, h, renderErr := welcomecard.GenerateGroupInfoJPEG(welcomecard.GroupInfoOptions{
			GroupName:     info.Name,
			Description:   info.Topic,
			MemberCount:   len(info.Participants),
			AdminCount:    admins,
			ActiveShields: activeShields,
			WelcomeOn:     welcomeOn,
			GoodbyeOn:     goodbyeOn,
			Locked:        info.Locked,
			Announce:      info.Announce,
			Approval:      info.Approval,
			GroupIcon:     groupIcon,
			ThemeMode:     themeMode,
		})
		release()
		if renderErr == nil && len(jpegData) > 0 {
			return reply(ctx, command.Reply{
				Image: &command.ImageReply{
					Data:     jpegData,
					Thumb:    thumbData,
					MIMEType: "image/jpeg",
					Width:    uint32(w),
					Height:   uint32(h),
					Caption:  cardCap.String(),
					Mentions: mentions,
				},
				Mentions: mentions,
			})
		} else if renderErr != nil {
			slog.Warn("render groupinfo card failed, falling back to text", "chat", msg.Chat, "error", renderErr)
		}
	}

	return reply(ctx, command.Reply{Text: fallbackCap.String(), Mentions: mentions})
}

func listAdmins(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroup(ctx, msg, reply)
	if !ok || err != nil {
		return err
	}
	var lines []string
	var mentions []string
	for _, p := range info.Participants {
		if !p.IsAdmin && !p.IsSuperAdmin {
			continue
		}
		role := "Admin"
		if p.IsSuperAdmin {
			role = "Owner"
		}
		lines = append(lines, fmt.Sprintf("> @%s — _%s_", jidUser(p.JID), role))
		mentions = append(mentions, p.JID)
	}
	if len(lines) == 0 {
		return reply(ctx, command.Reply{Text: "No admins found in this group."})
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("*GROUP ADMINS (%d)*\n%s\n\n%s", len(lines), helpMenuRule, strings.Join(lines, "\n")),
		Mentions: mentions,
	})
}

func tagAll(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	var b strings.Builder
	if note := strings.TrimSpace(strings.Join(args, " ")); note != "" {
		b.WriteString(note)
		b.WriteString("\n\n")
	}
	mentions := make([]string, 0, len(info.Participants))
	for i, p := range info.Participants {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "@%s", jidUser(p.JID))
		mentions = append(mentions, p.JID)
	}
	return reply(ctx, command.Reply{VerbatimText: true, Text: b.String(), Mentions: mentions})
}

func hideTag(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		text = "Attention everyone."
	}
	mentions := make([]string, 0, len(info.Participants))
	for _, p := range info.Participants {
		mentions = append(mentions, p.JID)
	}
	return reply(ctx, command.Reply{VerbatimText: true, Text: text, Mentions: mentions})
}

func addMembers(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleParticipantAction(ctx, msg, args, reply, command.ParticipantAdd, "Usage: "+botPrefix()+"add <phone_number...>", "Added %d member(s).")
}

func kickMembers(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleParticipantAction(ctx, msg, args, reply, command.ParticipantRemove, "Mention, reply to, or pass the phone number of the member(s) to remove.", "Removed %d member(s).")
}

func promoteMembers(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleParticipantAction(ctx, msg, args, reply, command.ParticipantPromote, "Mention, reply to, or pass the phone number of the member(s) to promote.", "Promoted %d member(s) to admin.")
}

func demoteMembers(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleParticipantAction(ctx, msg, args, reply, command.ParticipantDemote, "Mention, reply to, or pass the phone number of the admin(s) to demote.", "Demoted %d admin(s).")
}

func handleParticipantAction(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, action command.ParticipantAction, usage, successFmt string) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, true)
	if !ok || err != nil {
		return err
	}
	targets := resolveTargets(msg, args)
	if len(targets) == 0 {
		return reply(ctx, command.Reply{Text: usage})
	}
	if action == command.ParticipantRemove || action == command.ParticipantDemote {
		for _, t := range targets {
			if info.Owner != "" && jidUser(t) == jidUser(info.Owner) {
				return reply(ctx, command.Reply{Text: "Cannot remove or demote the group owner."})
			}
			if info.BotJID != "" && jidUser(t) == jidUser(info.BotJID) && action == command.ParticipantRemove {
				return reply(ctx, command.Reply{Text: "Use " + botPrefix() + "leave to remove me from the group."})
			}
		}
	}
	if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, targets, action); err != nil {
		slog.Error("update group participants", "action", action, "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Failed to %s member(s): %v", action, err)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf(successFmt, len(targets))})
}

func muteGroup(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleScheduledAnnounce(ctx, msg, args, reply, true)
}

func unmuteGroup(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleScheduledAnnounce(ctx, msg, args, reply, false)
}

func handleScheduledAnnounce(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, muteNow bool) error {
	if len(args) == 0 {
		return setAnnounce(ctx, msg, reply, muteNow)
	}
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	schedStore, hasSched := msg.ModerationStore.(command.ScheduledActionStore)
	if !hasSched {
		return reply(ctx, command.Reply{Text: "Scheduled group timers are unavailable right now."})
	}

	first := strings.ToLower(strings.TrimSpace(args[0]))
	if first == "cancel" || first == "clear" || first == "off" {
		d1, _ := schedStore.DeleteScheduledAction(ctx, msg.Chat, "mute")
		d2, _ := schedStore.DeleteScheduledAction(ctx, msg.Chat, "unmute")
		if d1 || d2 {
			return reply(ctx, command.Reply{Text: "⏱️ Cancelled scheduled mute/unmute timers for this group."})
		}
		return reply(ctx, command.Reply{Text: "No scheduled mute/unmute timers are active in this group."})
	}

	delayedAction := false
	durArg := first
	if first == "in" && len(args) >= 2 {
		delayedAction = true
		durArg = strings.TrimSpace(args[1])
	}
	dur, err := parseDurationExpr(durArg)
	if err != nil || dur < 10*time.Second || dur > 30*24*time.Hour {
		cmdName := "mute"
		if !muteNow {
			cmdName = "unmute"
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%s%s [duration | in <duration> | cancel]` (10s–30d)", botPrefix(), cmdName)})
	}

	fireAt := time.Now().Add(dur).Unix()
	if delayedAction {
		act := "mute"
		label := "mute"
		if !muteNow {
			act = "unmute"
			label = "unmute"
		}
		if err := schedStore.UpsertScheduledAction(ctx, command.ScheduledAction{
			GroupJID:  msg.Chat,
			Action:    act,
			FireAt:    fireAt,
			CreatedBy: msg.Sender,
		}); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't schedule the group timer."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("⏱️ Scheduled group *%s* in *%s*.", label, formatDurationShort(dur))})
	}

	if err := msg.GroupService.SetAnnounce(ctx, msg.Chat, muteNow); err != nil {
		slog.Error("set group announce", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update group messaging settings."})
	}
	revertAct := "unmute"
	nowLabel := "muted"
	revertLabel := "unmuted"
	if !muteNow {
		revertAct = "mute"
		nowLabel = "unmuted"
		revertLabel = "muted"
	}
	if err := schedStore.UpsertScheduledAction(ctx, command.ScheduledAction{
		GroupJID:  msg.Chat,
		Action:    revertAct,
		FireAt:    fireAt,
		CreatedBy: msg.Sender,
	}); err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Group %s, but couldn't schedule auto-%s.", nowLabel, revertLabel)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("🔒 Group *%s* — will automatically be *%s* in *%s*.", nowLabel, revertLabel, formatDurationShort(dur))})
}

func pollCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	raw := strings.TrimSpace(strings.Join(args, " "))
	selectable := 1
	if strings.Contains(raw, "--multi") {
		selectable = 0
		raw = strings.TrimSpace(strings.ReplaceAll(raw, "--multi", ""))
	}
	if !strings.Contains(raw, "|") {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Usage: `%spoll Question | Option 1 | Option 2 [| ...] [--multi]`", botPrefix()),
		})
	}
	parts := strings.Split(raw, "|")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if t := strings.TrimSpace(part); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) < 3 {
		return reply(ctx, command.Reply{Text: "Provide a question and at least 2 options separated by `|`."})
	}
	question := cleaned[0]
	options := cleaned[1:]
	if len(options) > 12 {
		options = options[:12]
	}
	return reply(ctx, command.Reply{
		Poll: &command.PollReply{
			Name:            question,
			Options:         options,
			SelectableCount: selectable,
		},
	})
}

func pinMessageCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if msg.Group {
		if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
			return err
		}
	}
	if msg.AccountService == nil {
		return reply(ctx, command.Reply{Text: "Message pinning service is unavailable."})
	}
	if strings.TrimSpace(msg.QuotedMessageID) == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Reply to any message with `%spin [24h|7d|30d]`.", botPrefix())})
	}
	durSec := uint32(7 * 24 * 3600)
	if len(args) > 0 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "24h", "1d":
			durSec = 24 * 3600
		case "7d", "1w":
			durSec = 7 * 24 * 3600
		case "30d", "1mo":
			durSec = 30 * 24 * 3600
		default:
			if d, err := parseDurationExpr(args[0]); err == nil && d >= time.Minute && d <= 30*24*time.Hour {
				durSec = uint32(d.Seconds())
			} else {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%spin [24h|7d|30d]`", botPrefix())})
			}
		}
	}
	if err := msg.AccountService.PinMessage(ctx, msg.Chat, msg.QuotedSender, msg.QuotedMessageID, msg.QuotedFromMe, true, durSec); err != nil {
		slog.Error("pin message", "chat", msg.Chat, "msg_id", msg.QuotedMessageID, "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't pin message: %v", err)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("📌 Message pinned for *%s*.", formatDurationShort(time.Duration(durSec)*time.Second))})
}

func unpinMessageCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if msg.Group {
		if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
			return err
		}
	}
	if msg.AccountService == nil {
		return reply(ctx, command.Reply{Text: "Message pinning service is unavailable."})
	}
	if strings.TrimSpace(msg.QuotedMessageID) == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Reply to a pinned message with `%sunpin`.", botPrefix())})
	}
	if err := msg.AccountService.PinMessage(ctx, msg.Chat, msg.QuotedSender, msg.QuotedMessageID, msg.QuotedFromMe, false, 0); err != nil {
		slog.Error("unpin message", "chat", msg.Chat, "msg_id", msg.QuotedMessageID, "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't unpin message: %v", err)})
	}
	return reply(ctx, command.Reply{Text: "📌 Message unpinned."})
}

func joinGroupCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if msg.AccountService == nil {
		return reply(ctx, command.Reply{Text: "Group join service is unavailable."})
	}
	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" {
		raw = strings.TrimSpace(msg.QuotedText)
	}
	if raw == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sjoingc <https://chat.whatsapp.com/... | code>`", botPrefix())})
	}
	jid, err := msg.AccountService.JoinGroupByLink(ctx, raw)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ Couldn't join group: %v", err)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Joined group `%s`.", jid)})
}

func fullPPCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	forGroup := len(args) > 0 && (strings.EqualFold(args[0], "group") || strings.EqualFold(args[0], "gc"))
	if forGroup {
		if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
			return err
		}
	} else if msg.AccountService == nil {
		return reply(ctx, command.Reply{Text: "Account profile photo service is unavailable."})
	}
	src := msg.MediaSource
	if src == nil {
		src = msg.QuotedMedia
	}
	if src == nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Attach or reply to an image with `%sfullpp [group]`.", botPrefix())})
	}
	att, err := src.Download(ctx)
	if err != nil || len(att.Data) == 0 {
		return reply(ctx, command.Reply{Text: "Couldn't download the image."})
	}
	if att.Kind != command.MediaImage {
		return reply(ctx, command.Reply{Text: "Profile photo must be an image."})
	}
	squareJPEG, err := makeFullSquareAvatarJPEG(att.Data)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't process image: %v", err)})
	}
	if forGroup {
		if err := msg.GroupService.SetPhoto(ctx, msg.Chat, squareJPEG); err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't update group photo: %v", err)})
		}
		return reply(ctx, command.Reply{Text: "🖼️ Full-frame group photo updated (no crop)."})
	}
	if err := msg.AccountService.SetSelfPhoto(ctx, squareJPEG); err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't update bot profile photo: %v", err)})
	}
	return reply(ctx, command.Reply{Text: "🖼️ Full-frame bot profile photo updated (no crop)."})
}

func setAnnounce(ctx context.Context, msg command.Message, reply command.ReplyFunc, announce bool) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if err := msg.GroupService.SetAnnounce(ctx, msg.Chat, announce); err != nil {
		slog.Error("set group announce", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update group messaging settings."})
	}
	if announce {
		return reply(ctx, command.Reply{Text: "Group muted: only admins can send messages now."})
	}
	return reply(ctx, command.Reply{Text: "Group unmuted: all members can send messages now."})
}

func lockGroup(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return setLocked(ctx, msg, reply, true)
}

func unlockGroup(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return setLocked(ctx, msg, reply, false)
}

func setLocked(ctx context.Context, msg command.Message, reply command.ReplyFunc, locked bool) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if err := msg.GroupService.SetLocked(ctx, msg.Chat, locked); err != nil {
		slog.Error("set group locked", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update group info lock settings."})
	}
	if locked {
		return reply(ctx, command.Reply{Text: "Group locked: only admins can edit group info."})
	}
	return reply(ctx, command.Reply{Text: "Group unlocked: all members can edit group info."})
}

func setGroupName(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	name := strings.TrimSpace(strings.Join(args, " "))
	if name == "" {
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "setname <new group name>"})
	}
	if err := msg.GroupService.SetName(ctx, msg.Chat, name); err != nil {
		slog.Error("set group name", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update the group name."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Group name updated to %q.", name)})
}

func setGroupDesc(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	desc := strings.TrimSpace(strings.Join(args, " "))
	if desc == "" {
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "setdesc <new description>"})
	}
	if err := msg.GroupService.SetDescription(ctx, msg.Chat, desc); err != nil {
		slog.Error("set group description", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update the group description."})
	}
	return reply(ctx, command.Reply{Text: "Group description updated."})
}

func setGroupPhoto(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if msg.MediaSource == nil {
		return reply(ctx, command.Reply{Text: "Attach or reply to an image, then send " + botPrefix() + "setpp."})
	}
	media, err := msg.MediaSource.Download(ctx)
	if err != nil {
		slog.Error("download group photo", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't download the image."})
	}
	if media.Kind != command.MediaImage {
		return reply(ctx, command.Reply{Text: "Group photo must be an image."})
	}
	if err := msg.GroupService.SetPhoto(ctx, msg.Chat, media.Data); err != nil {
		slog.Error("set group photo", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update the group photo."})
	}
	return reply(ctx, command.Reply{Text: "Group photo updated."})
}

func getInviteLink(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return inviteLink(ctx, msg, reply, false)
}

func resetInviteLink(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	return inviteLink(ctx, msg, reply, true)
}

func inviteLink(ctx context.Context, msg command.Message, reply command.ReplyFunc, reset bool) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	link, err := msg.GroupService.GetInviteLink(ctx, msg.Chat, reset)
	if err != nil {
		slog.Error("get invite link", "chat", msg.Chat, "reset", reset, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't fetch the group invite link."})
	}
	if reset {
		return reply(ctx, command.Reply{Text: "Invite link reset:\n" + link})
	}
	return reply(ctx, command.Reply{Text: "Group invite link:\n" + link})
}

func setJoinApproval(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "approval <on|off>"})
	}
	var mode bool
	switch strings.ToLower(args[0]) {
	case "on", "true", "enable":
		mode = true
	case "off", "false", "disable":
		mode = false
	default:
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "approval <on|off>"})
	}
	if err := msg.GroupService.SetJoinApproval(ctx, msg.Chat, mode); err != nil {
		slog.Error("set join approval", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update join approval mode."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Join approval mode turned %s.", boolLabel(mode, "on", "off"))})
}

func listJoinRequests(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	reqs, err := msg.GroupService.GetJoinRequests(ctx, msg.Chat)
	if err != nil {
		slog.Error("get join requests", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load pending join requests."})
	}
	if len(reqs) == 0 {
		return reply(ctx, command.Reply{Text: "No pending join requests."})
	}
	var lines []string
	var mentions []string
	for _, r := range reqs {
		lines = append(lines, "- @"+jidUser(r.JID))
		mentions = append(mentions, r.JID)
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("Pending join requests (%d):\n%s", len(reqs), strings.Join(lines, "\n")),
		Mentions: mentions,
	})
}

func approveJoinRequests(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleJoinRequests(ctx, msg, args, reply, true)
}

func rejectJoinRequests(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return handleJoinRequests(ctx, msg, args, reply, false)
}

func handleJoinRequests(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, approve bool) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	var targets []string
	if len(args) > 0 && strings.EqualFold(args[0], "all") {
		reqs, err := msg.GroupService.GetJoinRequests(ctx, msg.Chat)
		if err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't load pending join requests."})
		}
		for _, r := range reqs {
			targets = append(targets, r.JID)
		}
		if len(targets) == 0 {
			return reply(ctx, command.Reply{Text: "No pending join requests."})
		}
	} else {
		targets = resolveTargets(msg, args)
	}
	if len(targets) == 0 {
		action := "reject"
		if approve {
			action = "approve"
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: %s%s <all|@user|phone_number>", botPrefix(), action)})
	}
	if err := msg.GroupService.UpdateJoinRequests(ctx, msg.Chat, targets, approve); err != nil {
		slog.Error("update join requests", "approve", approve, "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update join requests."})
	}
	if approve {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Approved %d join request(s).", len(targets))})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Rejected %d join request(s).", len(targets))})
}

func setMemberAddMode(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "addmode <admins|all>"})
	}
	var allowAll bool
	switch strings.ToLower(args[0]) {
	case "all", "everyone", "members":
		allowAll = true
	case "admins", "admin":
		allowAll = false
	default:
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "addmode <admins|all>"})
	}
	if err := msg.GroupService.SetMemberAddMode(ctx, msg.Chat, allowAll); err != nil {
		slog.Error("set member add mode", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update member add mode."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Who can add members: %s.", boolLabel(allowAll, "everyone", "admins only"))})
}

func setEphemeral(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "ephemeral <off|24h|7d|90d>"})
	}
	var seconds uint32
	switch strings.ToLower(args[0]) {
	case "off", "0":
		seconds = 0
	case "24h", "1d":
		seconds = 86400
	case "7d", "1w":
		seconds = 7 * 86400
	case "90d", "3m":
		seconds = 90 * 86400
	default:
		return reply(ctx, command.Reply{Text: "Supported durations: off, 24h, 7d, 90d."})
	}
	if err := msg.GroupService.SetDisappearing(ctx, msg.Chat, seconds); err != nil {
		slog.Error("set disappearing timer", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update disappearing messages timer."})
	}
	return reply(ctx, command.Reply{Text: "Disappearing messages set to " + formatEphemeral(seconds) + "."})
}

func deleteQuotedMessage(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); !ok || err != nil {
		return err
	}
	if msg.QuotedMessageID == "" {
		return reply(ctx, command.Reply{Text: "Reply to the message you want to delete, then send " + botPrefix() + "del."})
	}
	if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.QuotedSender, msg.QuotedMessageID); err != nil {
		slog.Error("revoke message", "chat", msg.Chat, "target", msg.QuotedMessageID, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't delete that message."})
	}
	return nil
}

func leaveGroup(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if err := reply(ctx, command.Reply{Text: "Leaving the group. Goodbye!"}); err != nil {
		return err
	}
	return msg.GroupService.Leave(ctx, msg.Chat)
}

func boolLabel(v bool, trueLabel, falseLabel string) string {
	if v {
		return trueLabel
	}
	return falseLabel
}

func formatEphemeral(seconds uint32) string {
	switch seconds {
	case 0:
		return "off"
	case 86400:
		return "24 hours"
	case 7 * 86400:
		return "7 days"
	case 90 * 86400:
		return "90 days"
	default:
		return fmt.Sprintf("%d seconds", seconds)
	}
}

func setWelcome(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Welcome settings storage is unavailable."})
	}

	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch sub {
	case "status":
		settings, err := msg.ModerationStore.GetWelcomeSettings(ctx, msg.Chat)
		if err != nil {
			slog.Error("get welcome settings", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't read welcome settings."})
		}
		cfg, _ := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat)
		bgData, _, _ := msg.ModerationStore.GetWelcomeBackground(ctx, msg.Chat)
		custom := strings.TrimSpace(settings.CustomText)
		if custom == "" {
			custom = "Default"
		}
		themeLabel := "Dark (Charcoal)"
		if strings.EqualFold(cfg.WelcomeTheme, "light") {
			themeLabel = "Light (Swiss Paper)"
		}
		bgLabel := "Default"
		if len(bgData) > 0 {
			bgLabel = "Custom image"
		}
		autoDelLabel := "Off"
		if cfg.WelcomeAutoDeleteSec > 0 {
			autoDelLabel = formatDurationShort(time.Duration(cfg.WelcomeAutoDeleteSec) * time.Second)
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf(
			"*WELCOME SETTINGS*\n%s\n\n> *Status:* %s\n> *Theme:* %s\n> *Backdrop:* %s\n> *Auto-Delete:* %s\n> *Caption:* %s\n\n_Run `%shelp welcome` for options_",
			helpMenuRule,
			boolLabel(settings.Enabled, "ON", "OFF"),
			themeLabel,
			bgLabel,
			autoDelLabel,
			custom,
			botPrefix(),
		)})
	case "on", "true", "enable":
		if err := msg.ModerationStore.SetWelcomeEnabled(ctx, msg.Chat, true); err != nil {
			slog.Error("set welcome enabled", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't update welcome setting."})
		}
		return reply(ctx, command.Reply{Text: "Welcome messages turned on. Run " + botPrefix() + "welcome test to preview the card."})
	case "off", "false", "disable":
		if err := msg.ModerationStore.SetWelcomeEnabled(ctx, msg.Chat, false); err != nil {
			slog.Error("set welcome enabled", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't update welcome setting."})
		}
		return reply(ctx, command.Reply{Text: "Welcome messages turned off."})
	case "theme":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "welcome theme <dark|light>"})
		}
		mode := strings.ToLower(strings.TrimSpace(args[1]))
		if mode != "dark" && mode != "light" {
			return reply(ctx, command.Reply{Text: "Supported themes: dark, light"})
		}
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "welcome_theme", mode); err != nil {
			slog.Error("set welcome theme", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't update welcome theme."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Welcome card theme set to *%s*. Run %swelcome test to preview it.", mode, botPrefix())})
	case "autodelete", "autodel":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "welcome autodelete <duration|off> (e.g. 5m, 1h)"})
		}
		raw := strings.ToLower(strings.TrimSpace(args[1]))
		if raw == "off" || raw == "0" || raw == "disable" {
			if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "welcome_autodelete_sec", "0"); err != nil {
				return reply(ctx, command.Reply{Text: "Couldn't update auto-delete timer."})
			}
			return reply(ctx, command.Reply{Text: "Welcome auto-delete turned OFF."})
		}
		d, err := parseDurationExpr(raw)
		if err != nil || d < 5*time.Second || d > 24*time.Hour {
			return reply(ctx, command.Reply{Text: "Auto-delete duration must be between 5s and 24h (or off)."})
		}
		sec := int(d.Seconds())
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "welcome_autodelete_sec", strconv.Itoa(sec)); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't save auto-delete timer."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Welcome messages will auto-delete after *%s*.", formatDurationShort(d))})
	case "bg", "backdrop", "background":
		if len(args) > 1 {
			sub2 := strings.ToLower(strings.TrimSpace(args[1]))
			if sub2 == "clear" || sub2 == "reset" || sub2 == "off" || sub2 == "remove" {
				if err := msg.ModerationStore.ClearWelcomeBackground(ctx, msg.Chat); err != nil {
					slog.Error("clear welcome background", "chat", msg.Chat, "error", err)
					return reply(ctx, command.Reply{Text: "Couldn't clear custom welcome backdrop."})
				}
				return reply(ctx, command.Reply{Text: "Custom welcome backdrop cleared. Default editorial gradient restored."})
			}
		}
		if msg.MediaSource == nil {
			return reply(ctx, command.Reply{Text: "Attach or reply to an image, then send " + botPrefix() + "welcome bg (or use " + botPrefix() + "welcome bg clear)."})
		}
		media, err := msg.MediaSource.Download(ctx)
		if err != nil {
			slog.Error("download welcome backdrop", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't download that image."})
		}
		if media.Kind != command.MediaImage {
			return reply(ctx, command.Reply{Text: "Welcome backdrop must be a photo/image."})
		}
		encoded, err := normalizeWelcomeBackground(media.Data)
		if err != nil {
			slog.Warn("encode welcome backdrop", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't process that image for the welcome card."})
		}
		if err := msg.ModerationStore.SetWelcomeBackground(ctx, msg.Chat, "image/jpeg", encoded); err != nil {
			slog.Error("save welcome backdrop", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't save custom welcome backdrop."})
		}
		return reply(ctx, command.Reply{Text: "Custom welcome backdrop saved! Run " + botPrefix() + "welcome test to preview the card."})
	case "set":
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "welcome set <message>\nPlaceholders: {user}, {group}, {count}"})
		}
		if len([]rune(text)) > 500 {
			return reply(ctx, command.Reply{Text: "Welcome message must be 500 characters or fewer."})
		}
		if err := msg.ModerationStore.SetWelcomeCustomText(ctx, msg.Chat, text); err != nil {
			slog.Error("set welcome custom text", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't save custom welcome message."})
		}
		return reply(ctx, command.Reply{Text: "Custom welcome message saved. Run " + botPrefix() + "welcome test to preview it."})
	case "reset", "clear":
		if err := msg.ModerationStore.SetWelcomeCustomText(ctx, msg.Chat, ""); err != nil {
			slog.Error("reset welcome custom text", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't reset custom welcome message."})
		}
		return reply(ctx, command.Reply{Text: "Custom welcome message reset to default."})
	case "test", "preview":
		if msg.WelcomeService == nil {
			return reply(ctx, command.Reply{Text: "Welcome preview service is unavailable right now."})
		}
		targetJID, nameHint := resolvePreviewTarget(msg)
		if err := msg.WelcomeService.SendWelcomePreview(ctx, msg.Chat, targetJID, nameHint); err != nil {
			slog.Error("send welcome preview", "chat", msg.Chat, "target", targetJID, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't send welcome preview."})
		}
		return nil
	default:
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "welcome <status|on|off|test|theme|bg|autodelete|set <msg>|reset>"})
	}
}

func setGoodbye(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Goodbye settings storage is unavailable."})
	}

	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch sub {
	case "status":
		cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat)
		if err != nil {
			slog.Error("get goodbye settings", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't read goodbye settings."})
		}
		custom := strings.TrimSpace(cfg.GoodbyeText)
		if custom == "" {
			custom = "Default"
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf(
			"*GOODBYE SETTINGS*\n%s\n\n> *Status:* %s\n> *Message:* %s\n\n_Run `%shelp goodbye` for options_",
			helpMenuRule,
			boolLabel(cfg.GoodbyeEnabled, "ON", "OFF"),
			custom,
			botPrefix(),
		)})
	case "on", "true", "enable":
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "goodbye_enabled", "1"); err != nil {
			slog.Error("set goodbye enabled", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't update goodbye setting."})
		}
		return reply(ctx, command.Reply{Text: "Goodbye messages turned on. Run " + botPrefix() + "goodbye test to preview it."})
	case "off", "false", "disable":
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "goodbye_enabled", "0"); err != nil {
			slog.Error("set goodbye enabled", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't update goodbye setting."})
		}
		return reply(ctx, command.Reply{Text: "Goodbye messages turned off."})
	case "set":
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "goodbye set <message>\nPlaceholders: {user}, {name}, {group}, {count}"})
		}
		if len([]rune(text)) > 500 {
			return reply(ctx, command.Reply{Text: "Goodbye message must be 500 characters or fewer."})
		}
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "goodbye_text", text); err != nil {
			slog.Error("set goodbye custom text", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't save custom goodbye message."})
		}
		return reply(ctx, command.Reply{Text: "Custom goodbye message saved. Run " + botPrefix() + "goodbye test to preview it."})
	case "reset", "clear":
		if err := msg.ModerationStore.SetGroupConfigField(ctx, msg.Chat, "goodbye_text", ""); err != nil {
			slog.Error("reset goodbye custom text", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't reset custom goodbye message."})
		}
		return reply(ctx, command.Reply{Text: "Custom goodbye message reset to default."})
	case "test", "preview":
		if msg.WelcomeService == nil {
			return reply(ctx, command.Reply{Text: "Welcome preview service is unavailable right now."})
		}
		targetJID, nameHint := resolvePreviewTarget(msg)
		if err := msg.WelcomeService.SendGoodbyePreview(ctx, msg.Chat, targetJID, nameHint); err != nil {
			slog.Error("send goodbye preview", "chat", msg.Chat, "target", targetJID, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't send goodbye preview."})
		}
		return nil
	default:
		return reply(ctx, command.Reply{Text: "Usage: " + botPrefix() + "goodbye <status|on|off|test|set <message>|reset>"})
	}
}

func resolvePreviewTarget(msg command.Message) (string, string) {
	targetJID := msg.Sender
	nameHint := msg.SenderName
	if len(msg.MentionedJIDs) > 0 && strings.TrimSpace(msg.MentionedJIDs[0]) != "" {
		targetJID = msg.MentionedJIDs[0]
		if targetJID != msg.Sender {
			nameHint = ""
		}
	} else if strings.TrimSpace(msg.QuotedSender) != "" {
		targetJID = msg.QuotedSender
		if targetJID != msg.Sender {
			nameHint = ""
		}
	}
	return targetJID, nameHint
}

func normalizeWelcomeBackground(raw []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty image")
	}
	const maxDim = 1600
	if w > maxDim || h > maxDim {
		var nw, nh int
		if w >= h {
			nw = maxDim
			nh = h * maxDim / w
		} else {
			nh = maxDim
			nw = w * maxDim / h
		}
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
		img = dst
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func makeFullSquareAvatarJPEG(raw []byte) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, fmt.Errorf("empty image")
	}
	const size = 640
	// Cover-crop center square, downscale tiny, and upscale back for a soft ambient blur backdrop.
	cropSide := sw
	if sh < cropSide {
		cropSide = sh
	}
	cx := b.Min.X + (sw-cropSide)/2
	cy := b.Min.Y + (sh-cropSide)/2
	cropRect := image.Rect(cx, cy, cx+cropSide, cy+cropSide)

	tiny := image.NewRGBA(image.Rect(0, 0, 24, 24))
	xdraw.BiLinear.Scale(tiny, tiny.Bounds(), src, cropRect, xdraw.Over, nil)

	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.BiLinear.Scale(canvas, canvas.Bounds(), tiny, tiny.Bounds(), xdraw.Over, nil)

	var fw, fh int
	if sw >= sh {
		fw = size
		fh = sh * size / sw
	} else {
		fh = size
		fw = sw * size / sh
	}
	if fw < 1 {
		fw = 1
	}
	if fh < 1 {
		fh = 1
	}
	ox := (size - fw) / 2
	oy := (size - fh) / 2
	fgRect := image.Rect(ox, oy, ox+fw, oy+fh)
	xdraw.CatmullRom.Scale(canvas, fgRect, src, b, xdraw.Over, nil)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
