package plugins

import (
	"context"
	"fmt"
	"image"
	"log/slog"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/shared"
)

func init() {
	command.Watch(watchGroupActivity)

	for _, cmd := range []command.Command{
		{
			Name:        "q",
			Aliases:     []string{"quote", "qc"},
			Category:    "Group (Members)",
			Description: "Turn a quoted message or text into an editorial quote card",
			Handler:     quoteCardCmd,
		},
		{
			Name:        "top",
			Aliases:     []string{"stats", "leaderboard", "lb"},
			Category:    "Group (Members)",
			Description: "Show the group activity leaderboard card (admins: !top auto daily|weekly|off)",
			Handler:     groupTopCmd,
		},
		{
			Name:        "inactive",
			Aliases:     []string{"ghosts", "lurkers"},
			Category:    "Group (Admins)",
			Description: "List or remove inactive members: !inactive [duration] [kick]",
			Handler:     inactiveMembersCmd,
		},
	} {
		command.Register(cmd)
	}
}

var activityWriteSem = make(chan struct{}, 32)

func watchGroupActivity(_ context.Context, msg command.Message, _ command.ReplyFunc) error {
	if !msg.Group || msg.FromMe || msg.ModerationStore == nil || owner.IsPrivate() {
		return nil
	}
	store := msg.ModerationStore
	chat := msg.Chat
	sender := msg.Sender
	senderName := msg.SenderName
	isSticker := msg.Sticker != nil

	select {
	case activityWriteSem <- struct{}{}:
		go func() {
			defer func() { <-activityWriteSem }()
			saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := store.RecordActivity(saveCtx, chat, sender, senderName, isSticker); err != nil {
				slog.Debug("record group activity", "chat", chat, "sender", sender, "error", err)
			}
		}()
	default:
		// Drop best-effort activity update under heavy DB backpressure so command lanes never stall.
	}
	return nil
}

func quoteCardCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	quoteText := strings.TrimSpace(msg.QuotedText)
	targetJID := strings.TrimSpace(msg.QuotedSender)
	nameHint := ""

	if quoteText == "" {
		quoteText = strings.TrimSpace(strings.Join(args, " "))
		targetJID = msg.Sender
		nameHint = msg.SenderName
	} else if len(args) > 0 && targetJID != "" {
		// Allow overriding the quoted snippet while still attributing the replied member.
		quoteText = strings.TrimSpace(strings.Join(args, " "))
	}

	if quoteText == "" {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Reply to a text message with %sq, or pass custom text: %sq <quote>", botPrefix(), botPrefix()),
		})
	}
	if targetJID == "" {
		targetJID = msg.Sender
		nameHint = msg.SenderName
	} else if targetJID == msg.Sender && nameHint == "" {
		nameHint = msg.SenderName
	}

	authorName := nameHint
	var avatarImg image.Image
	if msg.ProfileLookup != nil {
		if resolved := strings.TrimSpace(msg.ProfileLookup.ResolvePublicName(ctx, msg.Chat, targetJID, nameHint)); resolved != "" && resolved != "New Member" {
			authorName = resolved
		}
		avatarImg = msg.ProfileLookup.FetchAvatar(ctx, msg.Chat, targetJID)
	}
	if strings.TrimSpace(authorName) == "" {
		authorName = "@" + jidUser(targetJID)
	}

	groupName := "SonicOS"
	if msg.Group && msg.GroupService != nil {
		if info, err := msg.GroupService.GetInfo(ctx, msg.Chat); err == nil && strings.TrimSpace(info.Name) != "" {
			groupName = info.Name
		}
	}

	themeMode := "dark"
	if msg.Group && msg.ModerationStore != nil {
		if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil && cfg.WelcomeTheme != "" {
			themeMode = cfg.WelcomeTheme
		}
	}

	release, err := shared.AcquireRenderSlot(ctx)
	if err != nil {
		return err
	}
	jpegData, thumbData, w, h, renderErr := welcomecard.GenerateQuoteJPEG(welcomecard.QuoteOptions{
		Quote:       quoteText,
		AuthorName:  authorName,
		GroupName:   groupName,
		AvatarImage: avatarImg,
		ThemeMode:   themeMode,
		Timestamp:   time.Now(),
	})
	release()
	if renderErr != nil {
		slog.Error("render quote card", "chat", msg.Chat, "error", renderErr)
		return reply(ctx, command.Reply{Text: "Couldn't render the quote card right now."})
	}

	return reply(ctx, command.Reply{
		Image: &command.ImageReply{
			Data:     jpegData,
			Thumb:    thumbData,
			MIMEType: "image/jpeg",
			Width:    uint32(w),
			Height:   uint32(h),
		},
	})
}

func groupTopCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if len(args) > 0 && strings.EqualFold(strings.TrimSpace(args[0]), "auto") {
		return handleTopAutoDigest(ctx, msg, args[1:], reply)
	}
	info, ok, err := requireGroup(ctx, msg, reply)
	if !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Activity tracking storage is unavailable right now."})
	}

	entries, totalMsgs, totalStickers, err := msg.ModerationStore.GetTopActivity(ctx, msg.Chat, 7)
	if err != nil {
		slog.Error("get top activity", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load the activity leaderboard right now."})
	}
	if len(entries) == 0 {
		return reply(ctx, command.Reply{Text: "No group activity has been recorded yet. Chat a bit and check back soon!"})
	}

	cardEntries := make([]welcomecard.LeaderboardEntry, 0, len(entries))
	groupTitle := strings.ToUpper(strings.TrimSpace(info.Name))
	var cardCap strings.Builder
	fmt.Fprintf(&cardCap, "*TOP CONTRIBUTORS — %s*\n_%d messages · %d stickers tracked_", groupTitle, totalMsgs, totalStickers)

	var fallbackCap strings.Builder
	fmt.Fprintf(&fallbackCap, "*TOP CONTRIBUTORS — %s*\n_%d messages · %d stickers tracked_\n", groupTitle, totalMsgs, totalStickers)

	for i, e := range entries {
		name := strings.TrimSpace(e.DisplayName)
		if msg.ProfileLookup != nil {
			if resolved := strings.TrimSpace(msg.ProfileLookup.ResolvePublicName(ctx, msg.Chat, e.UserJID, name)); resolved != "" && resolved != "New Member" {
				name = resolved
			}
		}
		if name == "" {
			name = jidUser(e.UserJID)
		}
		cardEntries = append(cardEntries, welcomecard.LeaderboardEntry{
			Name:     name,
			Messages: e.Messages,
			Stickers: e.Stickers,
		})
		fmt.Fprintf(&fallbackCap, "\n%d. *%s* — %d msgs (%d stickers)", i+1, name, e.Messages, e.Stickers)
	}

	var groupIcon image.Image
	if msg.ProfileLookup != nil {
		groupIcon = msg.ProfileLookup.FetchGroupIcon(ctx, msg.Chat)
	}
	themeMode := "dark"
	if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil && cfg.WelcomeTheme != "" {
		themeMode = cfg.WelcomeTheme
	}

	if release, slotErr := shared.AcquireRenderSlot(ctx); slotErr == nil {
		jpegData, thumbData, w, h, renderErr := welcomecard.GenerateLeaderboardJPEG(welcomecard.LeaderboardOptions{
			GroupName:     info.Name,
			GroupIcon:     groupIcon,
			TotalMessages: totalMsgs,
			TotalStickers: totalStickers,
			Entries:       cardEntries,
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
				},
			})
		} else if renderErr != nil {
			slog.Warn("render leaderboard card failed, falling back to text", "chat", msg.Chat, "error", renderErr)
		}
	}

	return reply(ctx, command.Reply{Text: fallbackCap.String()})
}

func handleTopAutoDigest(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	schedStore, ok := msg.ModerationStore.(command.ScheduledActionStore)
	if !ok {
		return reply(ctx, command.Reply{Text: "Scheduled digest storage is unavailable right now."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		s, _ := msg.ModerationStore.GetShields(ctx, msg.Chat)
		mode := s.TopDigest
		if mode == "" {
			mode = "off"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("> *Leaderboard digest:* %s\n> *Change:* %stop auto <daily|weekly|off>", strings.ToUpper(mode), p),
		})
	}
	mode := strings.ToLower(strings.TrimSpace(args[0]))
	switch mode {
	case "daily", "day":
		_, _ = schedStore.DeleteScheduledAction(ctx, msg.Chat, "top_weekly")
		if err := schedStore.UpsertScheduledAction(ctx, command.ScheduledAction{
			GroupJID:    msg.Chat,
			Action:      "top_daily",
			FireAt:      time.Now().Add(24 * time.Hour).Unix(),
			IntervalSec: 24 * 3600,
			CreatedBy:   msg.Sender,
		}); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't schedule daily digest."})
		}
		_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "top_digest", "daily")
		return reply(ctx, command.Reply{Text: "📊 *Daily* activity leaderboard digest turned *ON* (posts every 24h)."})
	case "weekly", "week":
		_, _ = schedStore.DeleteScheduledAction(ctx, msg.Chat, "top_daily")
		if err := schedStore.UpsertScheduledAction(ctx, command.ScheduledAction{
			GroupJID:    msg.Chat,
			Action:      "top_weekly",
			FireAt:      time.Now().Add(7 * 24 * time.Hour).Unix(),
			IntervalSec: 7 * 24 * 3600,
			CreatedBy:   msg.Sender,
		}); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't schedule weekly digest."})
		}
		_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "top_digest", "weekly")
		return reply(ctx, command.Reply{Text: "📊 *Weekly* activity leaderboard digest turned *ON* (posts every 7d)."})
	case "off", "disable", "stop":
		_, _ = schedStore.DeleteScheduledAction(ctx, msg.Chat, "top_daily")
		_, _ = schedStore.DeleteScheduledAction(ctx, msg.Chat, "top_weekly")
		_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "top_digest", "off")
		return reply(ctx, command.Reply{Text: "📊 Auto leaderboard digest turned *OFF*."})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%stop auto <daily|weekly|off|status>`", p)})
	}
}

func inactiveMembersCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	doKick := false
	durArg := "30d"
	for _, a := range args {
		low := strings.ToLower(strings.TrimSpace(a))
		switch low {
		case "kick", "remove", "--kick":
			doKick = true
		case "":
		default:
			durArg = low
		}
	}

	info, ok, err := requireGroupAdmin(ctx, msg, reply, doKick)
	if !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Activity tracking storage is unavailable right now."})
	}

	dur, err := parseDurationExpr(durArg)
	if err != nil || dur < time.Hour {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sinactive [duration>=1h] [kick]` (e.g. `14d`, `30d`)", botPrefix())})
	}

	cutoff := time.Now().Add(-dur).Unix()
	rows, err := msg.ModerationStore.GetInactiveActivity(ctx, msg.Chat, cutoff, 50)
	if err != nil {
		slog.Error("get inactive activity", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load inactive member activity right now."})
	}

	participantByUser := make(map[string]command.GroupParticipant, len(info.Participants))
	for _, p := range info.Participants {
		participantByUser[jidUser(p.JID)] = p
		if p.PhoneNumber != "" {
			participantByUser[jidUser(p.PhoneNumber)] = p
		}
		if p.LID != "" {
			participantByUser[jidUser(p.LID)] = p
		}
	}
	botID := jidUser(info.BotJID)
	botLID := jidUser(info.BotLID)

	type inactiveTarget struct {
		jid  string
		user string
		age  string
		msgs int
	}
	var targets []inactiveTarget
	seenUsers := make(map[string]struct{})
	for _, r := range rows {
		uid := jidUser(r.UserJID)
		if uid == "" || uid == botID || (botLID != "" && uid == botLID) {
			continue
		}
		p, inGroup := participantByUser[uid]
		if !inGroup || p.IsAdmin || p.IsSuperAdmin {
			continue
		}
		canonUser := jidUser(p.JID)
		if _, dup := seenUsers[canonUser]; dup {
			continue
		}
		seenUsers[canonUser] = struct{}{}
		ageStr := "unknown"
		if r.LastSeen > 0 {
			ageStr = formatDurationShort(time.Since(time.Unix(r.LastSeen, 0))) + " ago"
		}
		targets = append(targets, inactiveTarget{
			jid:  p.JID,
			user: canonUser,
			age:  ageStr,
			msgs: r.Messages,
		})
	}

	if len(targets) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("No tracked non-admin members have been inactive for over *%s*.", formatDurationShort(dur))})
	}

	if !doKick {
		limit := len(targets)
		if limit > 25 {
			limit = 25
		}
		var b strings.Builder
		var mentions []string
		fmt.Fprintf(&b, "*INACTIVE MEMBERS (>%s): %d*\n%s\n\n", formatDurationShort(dur), len(targets), helpMenuRule)
		for i := 0; i < limit; i++ {
			t := targets[i]
			fmt.Fprintf(&b, "> %d. @%s — last seen %s (%d msgs)\n", i+1, t.user, t.age, t.msgs)
			mentions = append(mentions, t.jid)
		}
		if len(targets) > limit {
			fmt.Fprintf(&b, "\n_...and %d more._", len(targets)-limit)
		}
		fmt.Fprintf(&b, "\n\n_Run `%sinactive %s kick` to remove these inactive members._", botPrefix(), durArg)
		return reply(ctx, command.Reply{Text: b.String(), Mentions: mentions})
	}

	const maxKickBatch = 20
	if len(targets) > maxKickBatch {
		targets = targets[:maxKickBatch]
	}
	kickJIDs := make([]string, 0, len(targets))
	mentions := make([]string, 0, len(targets))
	for _, t := range targets {
		kickJIDs = append(kickJIDs, t.jid)
		mentions = append(mentions, t.jid)
	}
	if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, kickJIDs, command.ParticipantRemove); err != nil {
		slog.Error("kick inactive members", "chat", msg.Chat, "count", len(kickJIDs), "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Failed to remove inactive members: %v", err)})
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("🧹 Removed *%d* inactive member(s) (>%s quiet).", len(kickJIDs), formatDurationShort(dur)),
		Mentions: mentions,
	})
}
