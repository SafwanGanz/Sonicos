package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

const (
	maxStickerStrikes  = 3
	floodStickerLimit  = 4
	spamMessageLimit   = 6
	floodWindowSeconds = 10
	shieldWarnCooldown = 10
)

var (
	groupLinkRe    = regexp.MustCompile(`(?i)\b(https?://|www\.|chat\.whatsapp\.com/|wa\.me/|t\.me/|discord\.gg/)`)
	linkURLTokenRe = regexp.MustCompile(`(?i)(?:https?://|www\.|chat\.whatsapp\.com/|wa\.me/|t\.me/|discord\.gg/)[^\s<>()]+`)
)

var curatedProfanityPreset = []string{
	"fuck", "fucking", "motherfucker", "bitch", "asshole",
	"bastard", "dickhead", "slut", "whore", "cunt",
	"faggot", "retard", "nigger", "nigga",
}

func init() {
	command.SetGroupGuard(moderateGroup)

	for _, cmd := range []command.Command{
		{
			Name:        "bansticker",
			Aliases:     []string{"blsticker", "blocksticker"},
			Category:    "Group (Admins)",
			Description: "Blacklist a replied sticker or sound sticker in this group",
			Handler:     banStickerCmd,
		},
		{
			Name:        "unbansticker",
			Aliases:     []string{"unblsticker", "allowsticker"},
			Category:    "Group (Admins)",
			Description: "Remove a sticker from this group's blacklist (reply or hash)",
			Handler:     unbanStickerCmd,
		},
		{
			Name:        "bannedstickers",
			Aliases:     []string{"blstickers", "stickerlist"},
			Category:    "Group (Admins)",
			Description: "List blacklisted stickers in this group",
			Handler:     listBannedStickersCmd,
		},
		{
			Name:        "warn",
			Aliases:     []string{"strike"},
			Category:    "Group (Admins)",
			Description: "Warn a member (auto-kicks at warnlimit): !warn @user [reason]",
			Handler:     warnMemberCmd,
		},
		{
			Name:        "warnings",
			Aliases:     []string{"warns", "strikes"},
			Category:    "Group (Admins)",
			Description: "Check a member's warning count",
			Handler:     warningsCmd,
		},
		{
			Name:        "resetwarns",
			Aliases:     []string{"clearwarns", "unwarn"},
			Category:    "Group (Admins)",
			Description: "Reset a member's warnings to 0",
			Handler:     resetWarningsCmd,
		},
		{
			Name:        "antiloud",
			Aliases:     []string{"antiearrape", "loudguard"},
			Category:    "Group (Admins)",
			Description: "Auto-guard against extremely loud audio & audio stickers: on, off, or dB",
			Handler:     antiLoudCmd,
		},
		{
			Name:        "antilink",
			Category:    "Group (Admins)",
			Description: "Moderate links and manage the group link blacklist",
			Handler:     antiLinkCmd,
		},
		{
			Name:        "antiword",
			Aliases:     []string{"antislang", "badwords"},
			Category:    "Group (Admins)",
			Description: "Block custom bad words/slurs: on|off|status, mode warn|delete|kick, preset on|off, add|del|list",
			Handler:     antiWordCmd,
		},
		{
			Name:        "antistatus",
			Aliases:     []string{"antigroupstatus", "antimentionstatus"},
			Category:    "Group (Admins)",
			Description: "Block WhatsApp group status posts/mentions: on|off|status, mode delete|warn|kick",
			Handler:     antiStatusCmd,
		},
		{
			Name:        "warnlimit",
			Aliases:     []string{"maxwarns", "strikelimit"},
			Category:    "Group (Admins)",
			Description: "Set warnings before auto-kick (1-20) or view current limit",
			Handler:     warnLimitCmd,
		},
		{
			Name:        "antispam",
			Category:    "Group (Admins)",
			Description: "Toggle message flood protection for non-admins: on or off",
			Handler:     antiSpamCmd,
		},
		{
			Name:        "antistickerflood",
			Aliases:     []string{"antiflood"},
			Category:    "Group (Admins)",
			Description: "Toggle sticker flood protection for non-admins: on or off",
			Handler:     antiStickerFloodCmd,
		},
		{
			Name:        "antiraid",
			Aliases:     []string{"raidshield"},
			Category:    "Group (Admins)",
			Description: "Toggle anti-raid join-flood protection: on or off",
			Handler:     antiRaidCmd,
		},
		{
			Name:        "antitag",
			Aliases:     []string{"antimasstag"},
			Category:    "Group (Admins)",
			Description: "Block mass mentions by non-admins: on|off|status|limit <2-100>|mode warn|delete|kick",
			Handler:     antiTagCmd,
		},
		{
			Name:        "antiforeign",
			Aliases:     []string{"foreignguard", "countryguard"},
			Category:    "Group (Admins)",
			Description: "Allow only specific country codes on join: on|off|status|allow|del|list",
			Handler:     antiForeignCmd,
		},
		{
			Name:        "antidemote",
			Category:    "Group (Admins)",
			Description: "Revert unauthorized admin demotions: on or off",
			Handler:     antiDemoteCmd,
		},
		{
			Name:        "antipromote",
			Category:    "Group (Admins)",
			Description: "Revert unauthorized member promotions: on or off",
			Handler:     antiPromoteCmd,
		},
		{
			Name:        "shields",
			Aliases:     []string{"shieldstatus"},
			Category:    "Group (Admins)",
			Description: "Show active group moderation shields and thresholds",
			Handler:     shieldsStatusCmd,
		},
	} {
		command.Register(cmd)
	}
}

func moderateGroup(ctx context.Context, msg command.Message, reply command.ReplyFunc) (bool, error) {
	if !msg.Group || msg.FromMe || msg.ModerationStore == nil || owner.IsPrivate() {
		return false, nil
	}
	if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err != nil {
		return false, err
	} else if !cfg.BotEnabled || !cfg.ModerationEnabled {
		return false, nil
	}

	if msg.Sticker != nil {

		if err := msg.ModerationStore.RememberSticker(ctx, msg.Chat, msg.ID, *msg.Sticker); err != nil {
			slog.Warn("cache incoming sticker metadata", "chat", msg.Chat, "message_id", msg.ID, "error", err)
		}

		entry, banned, err := msg.ModerationStore.IsStickerBanned(ctx, msg.Chat, msg.Sticker.FileSHA256, msg.Sticker.AudioSHA256)
		if err != nil {
			return false, err
		}
		if banned {
			return true, handleBlacklistedStickerMatch(ctx, msg, entry, reply)
		}
	}

	if !msg.IsGroupStatus && msg.Text != "" && countRecognizedLinks(msg.Text) > 0 {
		userJIDs := linkBlacklistJIDs(msg)
		if len(userJIDs) > 0 {
			blacklisted, err := msg.ModerationStore.IsLinkBlacklisted(ctx, msg.Chat, userJIDs)
			if err != nil {
				slog.Error("check group link blacklist", "chat", msg.Chat, "sender", msg.Sender, "error", err)
			} else if blacklisted {
				return true, kickLinkBlacklistMember(ctx, msg, reply, "is on this group's link blacklist and was removed.")
			}
		}
	}

	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		slog.Warn("load group shields", "chat", msg.Chat, "error", err)
		return false, err
	}
	if !shields.AntiLoud && !shields.AntiLink && !shields.AntiWord && !shields.AntiStatus && !shields.AntiSpam && !shields.AntiStickerFlood && !shields.AntiTag {
		return false, nil
	}
	if msg.GroupService == nil {
		return false, nil
	}
	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		slog.Error("fetch group info for shields", "chat", msg.Chat, "error", err)
		return false, err
	}

	userID := jidUser(msg.Sender)
	isAdmin := owner.IsAuthorized(msg.FromMe, msg.Sender, msg.SenderAlt) ||
		isParticipantAdmin(info, msg.Sender) ||
		isParticipantAdmin(info, msg.SenderAlt)
	botIsAdmin := isBotAdmin(info)

	if shields.AntiLoud {
		if triggered, err := checkAntiLoud(ctx, msg, shields, userID, isAdmin, botIsAdmin, reply); err != nil || triggered {
			return triggered, err
		}
	}

	if isAdmin {
		return false, nil
	}

	warnLimit := effectiveWarnLimit(shields)

	if shields.AntiStatus && msg.IsGroupStatus {
		mode := shields.AntiStatusMode
		if mode == "" {
			mode = "delete"
		}
		return true, applyShieldViolation(ctx, msg, userID, "posted a group status mention", mode, "status_warn", warnLimit, botIsAdmin, reply)
	}

	if shields.AntiTag {
		tagLimit := shields.AntiTagLimit
		if tagLimit < 2 {
			tagLimit = 10
		}
		if len(msg.MentionedJIDs) >= tagLimit {
			mode := shields.AntiTagMode
			if mode == "" {
				mode = "warn"
			}
			return true, applyShieldViolation(ctx, msg, userID, fmt.Sprintf("mass-tagged %d members", len(msg.MentionedJIDs)), mode, "tag_warn", warnLimit, botIsAdmin, reply)
		}
	}

	if shields.AntiLink && msg.Text != "" {
		if !msg.IsGroupStatus && countRecognizedLinks(msg.Text) >= 3 {
			userJIDs := linkBlacklistJIDs(msg)
			if len(userJIDs) == 0 {
				return true, reply(ctx, command.Reply{Text: "I couldn't verify the sender's WhatsApp ID, so the link blacklist was not changed."})
			}
			if err := msg.ModerationStore.AddLinkBlacklist(ctx, msg.Chat, userJIDs, "auto:3-links"); err != nil {
				slog.Error("persist automatic link blacklist", "chat", msg.Chat, "sender", msg.Sender, "error", err)
				return true, kickLinkBlacklistMember(ctx, msg, reply, "sent at least three links. The removal was attempted, but the blacklist could not be saved; check the bot logs.")
			}
			return true, kickLinkBlacklistMember(ctx, msg, reply, "sent at least three links, was blacklisted, and was removed.")
		}
		if blocked, matched := shouldBlockLink(msg.Text, shields); blocked {
			reason := "sent a blocked link"
			if matched != "" {
				reason = fmt.Sprintf("sent a blocked link (%s)", matched)
			}
			mode := shields.AntiLinkMode
			if mode == "" {
				mode = "warn"
			}
			return true, applyShieldViolation(ctx, msg, userID, reason, mode, "link_warn", warnLimit, botIsAdmin, reply)
		}
	}

	if shields.AntiWord && msg.Text != "" {
		if matched, blocked := findBlockedWord(msg.Text, shields); blocked {
			mode := shields.AntiWordMode
			if mode == "" {
				mode = "warn"
			}
			return true, applyShieldViolation(ctx, msg, userID, fmt.Sprintf("used a blocked word (%q)", matched), mode, "word_warn", warnLimit, botIsAdmin, reply)
		}
	}

	if shields.AntiStickerFlood && msg.Sticker != nil {
		count, err := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "stkflood", userID, floodWindowSeconds)
		if err == nil && count > floodStickerLimit {
			if botIsAdmin {
				if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
					slog.Warn("revoke sticker flood", "chat", msg.Chat, "message_id", msg.ID, "error", err)
				}
			}
			if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "stkflood_warn", userID, shieldWarnCooldown); w == 1 {
				if botIsAdmin {
					return true, enforceStrikeOnly(ctx, msg, userID, "flooded stickers", reply)
				}
				return true, reply(ctx, command.Reply{
					Text:     fmt.Sprintf("⚠️ @%s, please stop flooding stickers.", userID),
					Mentions: []string{msg.Sender},
				})
			}
			return true, nil
		}

	}

	if shields.AntiSpam {
		count, err := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "msgspam", userID, floodWindowSeconds)
		if err == nil && count > spamMessageLimit {
			if botIsAdmin {
				if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
					slog.Warn("revoke spam message", "chat", msg.Chat, "message_id", msg.ID, "error", err)
				}
			}
			if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "msgspam_warn", userID, shieldWarnCooldown); w == 1 {
				if botIsAdmin {
					return true, enforceStrikeOnly(ctx, msg, userID, "spammed messages", reply)
				}
				return true, reply(ctx, command.Reply{
					Text:     fmt.Sprintf("⚠️ @%s, please slow down and stop spamming.", userID),
					Mentions: []string{msg.Sender},
				})
			}
			return true, nil
		}
	}

	return false, nil
}

func countRecognizedLinks(text string) int {
	return len(groupLinkRe.FindAllStringIndex(text, -1))
}

func linkBlacklistJIDs(msg command.Message) []string {
	candidates := []string{msg.SenderAlt, msg.Sender}
	seen := make(map[string]struct{}, len(candidates))
	jids := make([]string, 0, len(candidates))
	for _, server := range []string{"s.whatsapp.net", "lid", "c.us"} {
		for _, candidate := range candidates {
			jid := normalizeRestrictJID(candidate)
			if jid == "" || !strings.HasSuffix(jid, "@"+server) {
				continue
			}
			if _, duplicate := seen[jid]; duplicate {
				continue
			}
			seen[jid] = struct{}{}
			jids = append(jids, jid)
		}
	}
	return jids
}

func kickLinkBlacklistMember(ctx context.Context, msg command.Message, reply command.ReplyFunc, notice string) error {
	if msg.GroupService == nil {
		return reply(ctx, command.Reply{Text: "I can't remove the blacklisted member because group administration is unavailable."})
	}
	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		slog.Error("fetch group info for link blacklist enforcement", "chat", msg.Chat, "sender", msg.Sender, "error", err)
		return reply(ctx, command.Reply{Text: "I couldn't verify group permissions, so I couldn't remove the blacklisted member."})
	}
	if !isBotAdmin(info) {
		return reply(ctx, command.Reply{Text: "I need to be a group administrator to remove blacklisted link senders."})
	}
	if strings.TrimSpace(msg.Sender) == "" {
		return reply(ctx, command.Reply{Text: "I couldn't verify the sender's WhatsApp ID, so I couldn't remove them."})
	}
	if msg.ID != "" {
		if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
			slog.Warn("revoke message from blacklisted link sender", "chat", msg.Chat, "message_id", msg.ID, "error", err)
		}
	}
	if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, []string{msg.Sender}, command.ParticipantRemove); err != nil {
		slog.Error("remove blacklisted link sender", "chat", msg.Chat, "sender", msg.Sender, "error", err)
		return reply(ctx, command.Reply{Text: "I couldn't remove the blacklisted member. Please check my administrator permissions."})
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("🚫 @%s %s", jidUser(msg.Sender), notice),
		Mentions: []string{msg.Sender},
	})
}

func handleBlacklistedStickerMatch(ctx context.Context, msg command.Message, entry command.BannedSticker, reply command.ReplyFunc) error {
	if msg.GroupService == nil {
		return nil
	}
	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		slog.Error("fetch group info for sticker moderation", "chat", msg.Chat, "error", err)
		return nil
	}

	userID := jidUser(msg.Sender)
	botIsAdmin := isBotAdmin(info)
	reasonSuffix := ""
	if strings.TrimSpace(entry.Reason) != "" {
		reasonSuffix = fmt.Sprintf(" Reason: %s.", strings.TrimSpace(entry.Reason))
	}

	if isParticipantAdmin(info, msg.Sender) {
		if botIsAdmin {
			if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
				slog.Error("revoke blacklisted sticker from admin", "chat", msg.Chat, "message_id", msg.ID, "error", err)
			}
			warnText := fmt.Sprintf("⚠️ @%s, that sticker is blacklisted in this group and was deleted.%s", userID, reasonSuffix)
			return reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}})
		}
		warnText := fmt.Sprintf("⚠️ @%s, that sticker is blacklisted in this group.%s", userID, reasonSuffix)
		return reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}})
	}

	if !botIsAdmin {
		warnText := fmt.Sprintf("⚠️ NSFW / 18+ sticker from @%s — watch at your own risk!%s", userID, reasonSuffix)
		if msg.Sticker.IsAudioSticker || entry.AudioSHA256 != "" {
			warnText = fmt.Sprintf("⚠️ NSFW / 18+ audio sticker from @%s — watch/listen at your own risk!%s", userID, reasonSuffix)
		}
		return reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}})
	}

	strikes, err := msg.ModerationStore.AddStrike(ctx, msg.Chat, userID)
	if err != nil {
		return err
	}
	warnLimit := maxStickerStrikes
	if shields, serr := msg.ModerationStore.GetShields(ctx, msg.Chat); serr == nil {
		warnLimit = effectiveWarnLimit(shields)
	}

	if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
		slog.Error("revoke blacklisted sticker", "chat", msg.Chat, "message_id", msg.ID, "error", err)
	}
	if strikes >= warnLimit {
		warnText := fmt.Sprintf(
			"@%s sent a blacklisted sticker and reached %d/%d warnings — removing from the group.%s",
			userID, strikes, warnLimit, reasonSuffix,
		)
		if err := reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}}); err != nil {
			return err
		}
		if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, []string{msg.Sender}, command.ParticipantRemove); err != nil {
			slog.Error("kick user after sticker strikes", "chat", msg.Chat, "user", msg.Sender, "error", err)
			return reply(ctx, command.Reply{Text: "Could not remove the user automatically; please remove them manually."})
		}
		if err := msg.ModerationStore.ResetStrikes(ctx, msg.Chat, userID); err != nil {
			slog.Warn("reset strikes after kick", "chat", msg.Chat, "user", userID, "error", err)
		}
		return nil
	}

	warnText := fmt.Sprintf(
		"⚠️ @%s, that sticker is blacklisted in this group and was deleted. Warning %d/%d (auto-removal at %d).%s",
		userID, strikes, warnLimit, warnLimit, reasonSuffix,
	)
	return reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}})
}

func checkAntiLoud(
	ctx context.Context,
	msg command.Message,
	shields command.GroupShields,
	userID string,
	isAdmin, botIsAdmin bool,
	reply command.ReplyFunc,
) (bool, error) {
	src := msg.StickerAudioSource
	if src == nil && msg.Sticker == nil && msg.MediaSource != nil {
		src = msg.MediaSource
	}
	if src == nil {
		return false, nil
	}
	loudCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	att, err := src.Download(loudCtx)
	if err != nil || att.Kind != command.MediaAudio {
		return false, nil
	}
	meanDB, maxDB, err := stickerConverter.MeasureLoudness(loudCtx, att.Data)
	if err != nil {
		slog.Debug("measure loudness skipped", "chat", msg.Chat, "error", err)
		return false, nil
	}
	if meanDB < shields.AntiLoudDB || maxDB < -2.0 {
		return false, nil
	}

	if isAdmin {
		if botIsAdmin {
			if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
				slog.Warn("revoke loud audio from admin", "chat", msg.Chat, "error", err)
			}
			return true, reply(ctx, command.Reply{
				Text:     fmt.Sprintf("⚠️ @%s, that audio is extremely loud (%.1f dB) and was deleted.", userID, meanDB),
				Mentions: []string{msg.Sender},
			})
		}
		return true, reply(ctx, command.Reply{
			Text:     fmt.Sprintf("⚠️ @%s, that audio is extremely loud (%.1f dB).", userID, meanDB),
			Mentions: []string{msg.Sender},
		})
	}

	if !botIsAdmin {
		return true, reply(ctx, command.Reply{
			Text:     fmt.Sprintf("⚠️ Extremely loud / earrape audio from @%s (%.1f dB) — listen at your own risk!", userID, meanDB),
			Mentions: []string{msg.Sender},
		})
	}
	return true, enforceMemberViolation(ctx, msg, userID, fmt.Sprintf("sent extremely loud audio (%.1f dB)", meanDB), reply)
}

func effectiveWarnLimit(shields command.GroupShields) int {
	if shields.WarnLimit >= 1 && shields.WarnLimit <= 20 {
		return shields.WarnLimit
	}
	return maxStickerStrikes
}

func applyShieldViolation(ctx context.Context, msg command.Message, userID, reason, mode, warnBucket string, warnLimit int, botIsAdmin bool, reply command.ReplyFunc) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "delete":
		if botIsAdmin && msg.GroupService != nil {
			if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
				slog.Warn("revoke shield violation", "chat", msg.Chat, "message_id", msg.ID, "error", err)
			}
			if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, warnBucket, userID, shieldWarnCooldown); w == 1 {
				return reply(ctx, command.Reply{
					Text:     fmt.Sprintf("⚠️ @%s %s and the message was deleted.", userID, reason),
					Mentions: []string{msg.Sender},
				})
			}
			return nil
		}
		if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, warnBucket, userID, shieldWarnCooldown); w == 1 {
			return reply(ctx, command.Reply{
				Text:     fmt.Sprintf("⚠️ @%s %s (not permitted here).", userID, reason),
				Mentions: []string{msg.Sender},
			})
		}
		return nil
	case "kick":
		if !botIsAdmin || msg.GroupService == nil {
			if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, warnBucket, userID, shieldWarnCooldown); w == 1 {
				return reply(ctx, command.Reply{
					Text:     fmt.Sprintf("⚠️ @%s %s (promote bot to admin to auto-remove).", userID, reason),
					Mentions: []string{msg.Sender},
				})
			}
			return nil
		}
		if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
			slog.Warn("revoke before instant kick", "chat", msg.Chat, "message_id", msg.ID, "error", err)
		}
		if err := reply(ctx, command.Reply{
			Text:     fmt.Sprintf("🚫 @%s %s — removing from the group.", userID, reason),
			Mentions: []string{msg.Sender},
		}); err != nil {
			return err
		}
		if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, []string{msg.Sender}, command.ParticipantRemove); err != nil {
			slog.Error("kick user on shield violation", "chat", msg.Chat, "user", msg.Sender, "error", err)
			return reply(ctx, command.Reply{Text: "Could not remove the user automatically; please remove them manually."})
		}
		_ = msg.ModerationStore.ResetStrikes(ctx, msg.Chat, userID)
		return nil
	default:
		if !botIsAdmin || msg.GroupService == nil {
			if w, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, warnBucket, userID, shieldWarnCooldown); w == 1 {
				return reply(ctx, command.Reply{
					Text:     fmt.Sprintf("⚠️ @%s %s (not permitted in this group).", userID, reason),
					Mentions: []string{msg.Sender},
				})
			}
			return nil
		}
		if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
			slog.Warn("revoke violating message", "chat", msg.Chat, "message_id", msg.ID, "error", err)
		}
		return enforceStrikeOnlyWithLimit(ctx, msg, userID, reason, warnLimit, reply)
	}
}

func enforceMemberViolation(ctx context.Context, msg command.Message, userID, reason string, reply command.ReplyFunc) error {
	if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.Sender, msg.ID); err != nil {
		slog.Warn("revoke violating message", "chat", msg.Chat, "message_id", msg.ID, "error", err)
	}
	return enforceStrikeOnly(ctx, msg, userID, reason, reply)
}

func enforceStrikeOnly(ctx context.Context, msg command.Message, userID, reason string, reply command.ReplyFunc) error {
	warnLimit := maxStickerStrikes
	if msg.ModerationStore != nil {
		if shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat); err == nil {
			warnLimit = effectiveWarnLimit(shields)
		}
	}
	return enforceStrikeOnlyWithLimit(ctx, msg, userID, reason, warnLimit, reply)
}

func enforceStrikeOnlyWithLimit(ctx context.Context, msg command.Message, userID, reason string, warnLimit int, reply command.ReplyFunc) error {
	if warnLimit <= 0 {
		warnLimit = maxStickerStrikes
	}
	strikes, err := msg.ModerationStore.AddStrike(ctx, msg.Chat, userID)
	if err != nil {
		return err
	}
	if strikes >= warnLimit {
		warnText := fmt.Sprintf(
			"@%s %s and reached %d/%d warnings — removing from the group.",
			userID, reason, strikes, warnLimit,
		)
		if err := reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}}); err != nil {
			return err
		}
		if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, []string{msg.Sender}, command.ParticipantRemove); err != nil {
			slog.Error("kick user after shield strikes", "chat", msg.Chat, "user", msg.Sender, "error", err)
			return reply(ctx, command.Reply{Text: "Could not remove the user automatically; please remove them manually."})
		}
		_ = msg.ModerationStore.ResetStrikes(ctx, msg.Chat, userID)
		return nil
	}
	warnText := fmt.Sprintf(
		"⚠️ @%s %s and the message was deleted. Warning %d/%d (auto-removal at %d).",
		userID, reason, strikes, warnLimit, warnLimit,
	)
	return reply(ctx, command.Reply{Text: warnText, Mentions: []string{msg.Sender}})
}

func containsLink(text string) bool {
	return groupLinkRe.MatchString(text)
}

func normalizeDomainPattern(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "*.")
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if host, _, ok := strings.Cut(s, ":"); ok && host != "" {
		s = host
	}
	s = strings.TrimPrefix(s, "www.")
	s = strings.Trim(s, ".,;:\"'()[]<>")
	return s
}

func domainMatchesPattern(host, pattern string) bool {
	if host == "" || pattern == "" {
		return false
	}
	return host == pattern || strings.HasSuffix(host, "."+pattern)
}

func extractURLHost(token string) string {
	raw := strings.TrimRight(strings.TrimSpace(token), ".,;:!?)'\"")
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return normalizeDomainPattern(token)
	}
	return normalizeDomainPattern(u.Hostname())
}

func shouldBlockLink(text string, shields command.GroupShields) (bool, string) {
	tokens := linkURLTokenRe.FindAllString(text, -1)
	hosts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if h := extractURLHost(tok); h != "" {
			hosts = append(hosts, h)
		}
	}

	if len(shields.AntiLinkBlock) > 0 {
		for _, field := range strings.Fields(text) {
			cand := normalizeDomainPattern(field)
			if cand == "" || !strings.Contains(cand, ".") {
				continue
			}
			for _, pat := range shields.AntiLinkBlock {
				if domainMatchesPattern(cand, pat) {
					hosts = append(hosts, cand)
					break
				}
			}
		}
	}

	if len(hosts) == 0 {
		if containsLink(text) && len(shields.AntiLinkBlock) == 0 {
			return true, ""
		}
		return false, ""
	}

	isAllowed := func(h string) bool {
		for _, allow := range shields.AntiLinkAllow {
			if domainMatchesPattern(h, allow) {
				return true
			}
		}
		return false
	}

	for _, h := range hosts {
		if isAllowed(h) {
			continue
		}
		if len(shields.AntiLinkBlock) == 0 {
			return true, h
		}
		for _, pat := range shields.AntiLinkBlock {
			if domainMatchesPattern(h, pat) {
				return true, h
			}
		}
	}
	return false, ""
}

func findBlockedWord(text string, shields command.GroupShields) (string, bool) {
	var words []string
	words = append(words, shields.AntiWordList...)
	if shields.AntiWordPreset {
		words = append(words, curatedProfanityPreset...)
	}
	if len(words) == 0 {
		return "", false
	}

	lower := strings.ToLower(text)
	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	tokenSet := make(map[string]struct{}, len(tokens))
	for _, tok := range tokens {
		tokenSet[tok] = struct{}{}
	}

	for _, w := range words {
		term := strings.ToLower(strings.TrimSpace(w))
		if term == "" {
			continue
		}
		if !strings.ContainsAny(term, " \t-_.") {
			if _, ok := tokenSet[term]; ok {
				return term, true
			}
			continue
		}
		pattern := `(?i)(?:^|[^a-z0-9])` + regexp.QuoteMeta(term) + `(?:$|[^a-z0-9])`
		if matched, _ := regexp.MatchString(pattern, lower); matched {
			return term, true
		}
	}
	return "", false
}

func resolveQuotedStickerInfo(ctx context.Context, msg command.Message) command.StickerInfo {
	var out command.StickerInfo
	if msg.QuotedSticker != nil {
		out = *msg.QuotedSticker
	}
	if msg.ModerationStore != nil && msg.QuotedMessageID != "" {
		if cached, ok, err := msg.ModerationStore.LookupSticker(ctx, msg.Chat, msg.QuotedMessageID); err == nil && ok {
			if out.FileSHA256 == "" {
				out.FileSHA256 = cached.FileSHA256
			}
			if out.AudioSHA256 == "" {
				out.AudioSHA256 = cached.AudioSHA256
			}
			if !out.IsAudioSticker {
				out.IsAudioSticker = cached.IsAudioSticker
			}
			if !out.IsAnimated {
				out.IsAnimated = cached.IsAnimated
			}
		}
	}
	return out
}

func shortHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

func banStickerCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Sticker moderation storage is unavailable right now."})
	}

	st := resolveQuotedStickerInfo(ctx, msg)
	if st.FileSHA256 == "" && st.AudioSHA256 == "" {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Reply to the sticker or sound sticker you want to blacklist, then send %sbansticker [reason].", botPrefix()),
		})
	}

	reason := strings.TrimSpace(strings.Join(args, " "))
	entry := command.BannedSticker{
		FileSHA256:  st.FileSHA256,
		AudioSHA256: st.AudioSHA256,
		Reason:      reason,
		AddedBy:     jidUser(msg.Sender),
	}
	if err := msg.ModerationStore.BanSticker(ctx, msg.Chat, entry); err != nil {
		slog.Error("ban sticker", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't blacklist that sticker. Try again."})
	}

	deleted := false
	if info.BotJID != "" && isParticipantAdmin(info, info.BotJID) && msg.QuotedMessageID != "" {
		if err := msg.GroupService.RevokeMessage(ctx, msg.Chat, msg.QuotedSender, msg.QuotedMessageID); err != nil {
			slog.Warn("revoke banned quoted sticker", "chat", msg.Chat, "message_id", msg.QuotedMessageID, "error", err)
		} else {
			deleted = true
		}
	}

	kindLabel := "Sticker"
	if st.IsAudioSticker || st.AudioSHA256 != "" {
		kindLabel = "Audio sticker"
	}
	idLabel := shortHash(st.FileSHA256)
	if st.AudioSHA256 != "" {
		if idLabel != "" {
			idLabel += " / audio:" + shortHash(st.AudioSHA256)
		} else {
			idLabel = "audio:" + shortHash(st.AudioSHA256)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "🚫 %s blacklisted (`%s`).", kindLabel, idLabel)
	if deleted {
		b.WriteString(" Quoted sticker deleted.")
	}
	if reason != "" {
		fmt.Fprintf(&b, "\nReason: %s", reason)
	}
	return reply(ctx, command.Reply{Text: b.String()})
}

func unbanStickerCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Sticker moderation storage is unavailable right now."})
	}

	if msg.QuotedSticker != nil || msg.QuotedMessageID != "" {
		st := resolveQuotedStickerInfo(ctx, msg)
		if st.FileSHA256 != "" || st.AudioSHA256 != "" {
			removed, err := msg.ModerationStore.UnbanSticker(ctx, msg.Chat, st.FileSHA256, st.AudioSHA256)
			if err != nil {
				slog.Error("unban quoted sticker", "chat", msg.Chat, "error", err)
				return reply(ctx, command.Reply{Text: "Couldn't remove that sticker from the blacklist."})
			}
			if !removed {
				return reply(ctx, command.Reply{Text: "That sticker is not on this group's blacklist."})
			}
			return reply(ctx, command.Reply{Text: "✅ Sticker removed from this group's blacklist."})
		}
	}

	if len(args) > 0 {
		removed, err := msg.ModerationStore.UnbanStickerByPrefix(ctx, msg.Chat, args[0])
		if err != nil {
			return reply(ctx, command.Reply{Text: err.Error()})
		}
		if !removed {
			return reply(ctx, command.Reply{Text: "No blacklisted sticker matched that hash prefix."})
		}
		return reply(ctx, command.Reply{Text: "✅ Sticker removed from this group's blacklist."})
	}

	return reply(ctx, command.Reply{
		Text: fmt.Sprintf("Reply to a sticker or pass its hash prefix from %sbannedstickers.", botPrefix()),
	})
}

func listBannedStickersCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Sticker moderation storage is unavailable right now."})
	}

	entries, err := msg.ModerationStore.ListBannedStickers(ctx, msg.Chat)
	if err != nil {
		slog.Error("list banned stickers", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load blacklisted stickers."})
	}
	if len(entries) == 0 {
		return reply(ctx, command.Reply{Text: "No stickers are blacklisted in this group."})
	}

	var b strings.Builder
	fmt.Fprintf(&b, "*BLACKLISTED STICKERS (%d)*\n%s\n\n", len(entries), helpMenuRule)
	for i, e := range entries {
		id := shortHash(e.FileSHA256)
		if id == "" {
			id = shortHash(e.AudioSHA256)
		}
		audioNote := ""
		if e.AudioSHA256 != "" {
			audioNote = " [audio:" + shortHash(e.AudioSHA256) + "]"
		}
		reason := ""
		if e.Reason != "" {
			reason = " — " + e.Reason
		}
		fmt.Fprintf(&b, "> %d. `%s`%s%s\n", i+1, id, audioNote, reason)
	}
	fmt.Fprintf(&b, "\n_Run `%sunbansticker <hash>` to remove_", botPrefix())
	return reply(ctx, command.Reply{Text: b.String()})
}

func warningsCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Sticker moderation storage is unavailable right now."})
	}

	warnLimit := maxStickerStrikes
	if shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat); err == nil {
		warnLimit = effectiveWarnLimit(shields)
	}
	targets := resolveTargets(msg, args)
	if len(targets) == 0 {
		targets = []string{msg.Sender}
	}
	var lines []string
	var mentions []string
	for _, t := range targets {
		uid := jidUser(t)
		count, err := msg.ModerationStore.GetStrikes(ctx, msg.Chat, uid)
		if err != nil {
			slog.Error("get warnings", "chat", msg.Chat, "user", uid, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't load warnings right now."})
		}
		lines = append(lines, fmt.Sprintf("> @%s: *%d/%d*", uid, count, warnLimit))
		if strings.Contains(t, "@") {
			mentions = append(mentions, t)
		}
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("*STICKER WARNINGS*\n%s\n\n%s", helpMenuRule, strings.Join(lines, "\n")),
		Mentions: mentions,
	})
}

func resetWarningsCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Sticker moderation storage is unavailable right now."})
	}

	targets := resolveTargets(msg, args)
	if len(targets) == 0 {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("Mention, reply to, or pass the phone number of the member(s) for %sresetwarns.", botPrefix()),
		})
	}
	for _, t := range targets {
		if err := msg.ModerationStore.ResetStrikes(ctx, msg.Chat, jidUser(t)); err != nil {
			slog.Error("reset warnings", "chat", msg.Chat, "user", t, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't reset warnings right now."})
		}
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Reset sticker warnings for %d member(s).", len(targets))})
}

func antiLoudCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: %santiloud <on|off|dB> (e.g. -6)", botPrefix())})
	}

	arg := strings.ToLower(strings.TrimSpace(args[0]))
	switch arg {
	case "on", "enable", "true":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_loud", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-loud setting."})
		}
		shields, _ := msg.ModerationStore.GetShields(ctx, msg.Chat)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🔊 Anti-earrape loudness guard turned ON (threshold: %.1f dB).", shields.AntiLoudDB)})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_loud", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-loud setting."})
		}
		return reply(ctx, command.Reply{Text: "🔇 Anti-earrape loudness guard turned OFF."})
	default:
		db, err := strconv.ParseFloat(strings.TrimSuffix(arg, "db"), 64)
		if err != nil || db > 0 || db < -30 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: %santiloud <on|off|-20..-1>", botPrefix())})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_loud_db", fmt.Sprintf("%.1f", db)); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-loud threshold."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_loud", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't enable anti-loud guard."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🔊 Anti-earrape loudness guard ON (threshold: %.1f dB).", db)})
	}
}

func antiLinkCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	p := botPrefix()
	if len(args) > 0 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "unblacklist":
			return unblacklistLinkMember(ctx, msg, info, args[1:], reply)
		case "blacklist", "blacklist-list", "blacklistlist", "list":
			if len(args) > 1 && !strings.EqualFold(strings.TrimSpace(args[1]), "list") {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santilink blacklist list`", p)})
			}
			return listLinkBlacklist(ctx, msg, reply)
		}
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load anti-link settings."})
	}
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		allowStr := "_none_"
		if len(shields.AntiLinkAllow) > 0 {
			allowStr = strings.Join(shields.AntiLinkAllow, ", ")
		}
		blockStr := "_all links_"
		if len(shields.AntiLinkBlock) > 0 {
			blockStr = strings.Join(shields.AntiLinkBlock, ", ")
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"> *Anti-Link Shield:* %s  ·  *Mode:* %s\n"+
					"> *Allowed domains:* %s\n"+
					"> *Blocked scope:* %s\n\n"+
					"Commands:\n"+
					"• `%santilink on|off`\n"+
					"• `%santilink mode warn|delete|kick`\n"+
					"• `%santilink allow <domains|clear>`\n"+
					"• `%santilink block <domains|clear>`\n"+
					"• `%santilink blacklist list`\n"+
					"• `%santilink unblacklist @member` _(or reply; kicked members may use their phone number)_\n"+
					"> With Anti-Link ON, three recognized links in one message automatically blacklist and remove a non-admin member.",
				boolLabel(shields.AntiLink, "ON", "OFF"), shields.AntiLinkMode,
				allowStr, blockStr, p, p, p, p, p, p,
			),
		})
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_link", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't enable anti-link."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🔗 *Anti-Link* turned *ON* (mode: `%s`).", shields.AntiLinkMode)})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_link", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't disable anti-link."})
		}
		return reply(ctx, command.Reply{Text: "🔗 *Anti-Link* turned *OFF*."})
	case "mode":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santilink mode <warn|delete|kick>`", p)})
		}
		mode := strings.ToLower(strings.TrimSpace(args[1]))
		if mode != "warn" && mode != "delete" && mode != "kick" {
			return reply(ctx, command.Reply{Text: "Mode must be `warn`, `delete`, or `kick`."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_link_mode", mode); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-link mode."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🔗 Anti-Link mode set to *%s*.", mode)})
	case "allow":
		return updateDomainListShield(ctx, msg, "anti_link_allow", "Allowed domains", shields.AntiLinkAllow, args[1:], reply, p+"antilink allow")
	case "block":
		return updateDomainListShield(ctx, msg, "anti_link_block", "Blocked domains", shields.AntiLinkBlock, args[1:], reply, p+"antilink block")
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santilink <on|off|status|mode|allow|block>`", p)})
	}
}

func unblacklistLinkMember(ctx context.Context, msg command.Message, info command.GroupInfo, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	targetJIDs, ok := resolveLinkBlacklistTarget(msg, info, args)
	if !ok {
		return reply(ctx, command.Reply{Text: fmt.Sprintf(
			"Usage: `%santilink unblacklist @member` or reply to their message. For members who have already left, use their phone number or WhatsApp JID.",
			p,
		)})
	}
	removed, err := msg.ModerationStore.RemoveLinkBlacklist(ctx, msg.Chat, targetJIDs)
	if err != nil {
		slog.Error("remove group link blacklist entry", "chat", msg.Chat, "target", targetJIDs, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't remove that member from the link blacklist."})
	}
	if !removed {
		return reply(ctx, command.Reply{Text: "That member is not on this group's link blacklist."})
	}
	return reply(ctx, command.Reply{Text: "Removed the member from this group's link blacklist."})
}

func resolveLinkBlacklistTarget(msg command.Message, info command.GroupInfo, args []string) ([]string, bool) {
	var target string
	switch {
	case len(msg.MentionedJIDs) > 0:
		if len(msg.MentionedJIDs) != 1 {
			return nil, false
		}
		target = normalizeRestrictJID(msg.MentionedJIDs[0])
		if !validLinkBlacklistJID(target) {
			return nil, false
		}
	case strings.TrimSpace(msg.QuotedMessageID) != "" || strings.TrimSpace(msg.QuotedSender) != "":
		if strings.TrimSpace(msg.QuotedMessageID) == "" {
			return nil, false
		}
		target = normalizeRestrictJID(msg.QuotedSender)
		if !validLinkBlacklistJID(target) {
			return nil, false
		}
	default:
		if len(args) != 1 {
			return nil, false
		}
		raw := strings.TrimSpace(args[0])
		if strings.Contains(raw, "@") {
			target = normalizeRestrictJID(raw)
			if !validLinkBlacklistJID(target) {
				return nil, false
			}
		} else {
			number := strings.TrimPrefix(raw, "+")
			if len(number) < 5 || len(number) > 15 {
				return nil, false
			}
			for _, digit := range number {
				if digit < '0' || digit > '9' {
					return nil, false
				}
			}
			target = number + "@s.whatsapp.net"
		}
	}

	for _, participant := range info.Participants {
		if participantHasJID(participant, target) {
			aliases := participantJIDs(participant)
			if len(aliases) > 0 {
				return aliases, true
			}
		}
	}
	return []string{target}, true
}

func validLinkBlacklistJID(jid string) bool {
	return strings.HasSuffix(jid, "@s.whatsapp.net") ||
		strings.HasSuffix(jid, "@lid") ||
		strings.HasSuffix(jid, "@c.us")
}

func listLinkBlacklist(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	entries, err := msg.ModerationStore.ListLinkBlacklist(ctx, msg.Chat)
	if err != nil {
		slog.Error("list group link blacklist", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load this group's link blacklist."})
	}
	if len(entries) == 0 {
		return reply(ctx, command.Reply{Text: "This group's link blacklist is empty."})
	}
	const maxShown = 50
	shown := entries
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}
	lines := make([]string, 0, len(shown)+1)
	for _, entry := range shown {
		lines = append(lines, "• "+entry.UserJID)
	}
	if len(entries) > len(shown) {
		lines = append(lines, fmt.Sprintf("…and %d more.", len(entries)-len(shown)))
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("*Link blacklist (%d):*\n%s", len(entries), strings.Join(lines, "\n"))})
}

func updateDomainListShield(ctx context.Context, msg command.Message, field, label string, current, args []string, reply command.ReplyFunc, usage string) error {
	if len(args) == 0 || strings.EqualFold(args[0], "list") {
		if len(current) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("%s: _none_\nUsage: `%s <domain1,domain2|clear>`", label, usage)})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("*%s (%d):* `%s`", label, len(current), strings.Join(current, "`, `"))})
	}
	if strings.EqualFold(args[0], "clear") || strings.EqualFold(args[0], "reset") {
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, field, ""); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update domain list."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Cleared %s.", strings.ToLower(label))})
	}
	if strings.EqualFold(args[0], "del") || strings.EqualFold(args[0], "remove") {
		toRemove := parseNormalizedCSVTokens(args[1:], normalizeDomainPattern)
		updated := removeTokens(current, toRemove)
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, field, strings.Join(updated, ",")); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update domain list."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Updated %s (%d remaining).", strings.ToLower(label), len(updated))})
	}
	if strings.EqualFold(args[0], "add") {
		args = args[1:]
	}
	added := parseNormalizedCSVTokens(args, normalizeDomainPattern)
	if len(added) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%s <domain1,domain2|clear|del domain>`", usage)})
	}
	updated := mergeUniqueTokens(current, added)
	if err := msg.ModerationStore.SetShield(ctx, msg.Chat, field, strings.Join(updated, ",")); err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't update domain list."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ %s: `%s`", label, strings.Join(updated, "`, `"))})
}

func antiWordCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load anti-word settings."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") || strings.EqualFold(args[0], "list") {
		wordList := "_none_"
		if len(shields.AntiWordList) > 0 {
			wordList = "`" + strings.Join(shields.AntiWordList, "`, `") + "`"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"> *Anti-Word Filter:* %s  ·  *Mode:* %s\n"+
					"> *Built-in Preset:* %s\n"+
					"> *Custom Words (%d):* %s\n\n"+
					"Commands:\n"+
					"• `%santiword on|off`\n"+
					"• `%santiword mode warn|delete|kick`\n"+
					"• `%santiword preset on|off`\n"+
					"• `%santiword add <words...>` · `%santiword del <words...>` · `%santiword clear`",
				boolLabel(shields.AntiWord, "ON", "OFF"), shields.AntiWordMode,
				boolLabel(shields.AntiWordPreset, "ON", "OFF"),
				len(shields.AntiWordList), wordList,
				p, p, p, p, p, p,
			),
		})
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't enable anti-word."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🤬 *Anti-Word* turned *ON* (mode: `%s`).", shields.AntiWordMode)})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't disable anti-word."})
		}
		return reply(ctx, command.Reply{Text: "🤬 *Anti-Word* turned *OFF*."})
	case "mode":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword mode <warn|delete|kick>`", p)})
		}
		mode := strings.ToLower(strings.TrimSpace(args[1]))
		if mode != "warn" && mode != "delete" && mode != "kick" {
			return reply(ctx, command.Reply{Text: "Mode must be `warn`, `delete`, or `kick`."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word_mode", mode); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-word mode."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🤬 Anti-Word mode set to *%s*.", mode)})
	case "preset":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword preset <on|off>`", p)})
		}
		enable, ok := parseOnOff(args[1])
		if !ok {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword preset <on|off>`", p)})
		}
		val := "0"
		if enable {
			val = "1"
			_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word", "1")
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word_preset", val); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-word preset."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🤬 Anti-Word built-in preset turned *%s*.", boolLabel(enable, "ON", "OFF"))})
	case "add":
		added := parseNormalizedCSVTokens(args[1:], func(s string) string { return strings.ToLower(strings.TrimSpace(s)) })
		if len(added) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword add word1, word2`", p)})
		}
		updated := mergeUniqueTokens(shields.AntiWordList, added)
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word_list", strings.Join(updated, ",")); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't save custom blocked words."})
		}
		_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word", "1")
		return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Added %d word(s). Total custom words: %d (Anti-Word ON).", len(added), len(updated))})
	case "del", "remove":
		toRemove := parseNormalizedCSVTokens(args[1:], func(s string) string { return strings.ToLower(strings.TrimSpace(s)) })
		if len(toRemove) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword del word1, word2`", p)})
		}
		updated := removeTokens(shields.AntiWordList, toRemove)
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word_list", strings.Join(updated, ",")); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update blocked words list."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Removed matching word(s). Total custom words: %d.", len(updated))})
	case "clear", "reset":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_word_list", ""); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't clear blocked words."})
		}
		return reply(ctx, command.Reply{Text: "Cleared all custom blocked words."})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiword <on|off|mode|preset|add|del|list|clear>`", p)})
	}
}

func antiStatusCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load anti-status settings."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"> *Anti-Status Mention Shield:* %s  ·  *Mode:* %s\nUsage: `%santistatus on|off` · `%santistatus mode delete|warn|kick`",
				boolLabel(shields.AntiStatus, "ON", "OFF"), shields.AntiStatusMode, p, p,
			),
		})
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_status", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't enable anti-status."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("📢 *Anti-Status* turned *ON* (mode: `%s`).", shields.AntiStatusMode)})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_status", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't disable anti-status."})
		}
		return reply(ctx, command.Reply{Text: "📢 *Anti-Status* turned *OFF*."})
	case "mode":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santistatus mode <delete|warn|kick>`", p)})
		}
		mode := strings.ToLower(strings.TrimSpace(args[1]))
		if mode != "delete" && mode != "warn" && mode != "kick" {
			return reply(ctx, command.Reply{Text: "Mode must be `delete`, `warn`, or `kick`."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_status_mode", mode); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update anti-status mode."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("📢 Anti-Status mode set to *%s*.", mode)})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santistatus <on|off|status|mode delete|warn|kick>`", p)})
	}
}

func warnLimitCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load warn limit."})
	}
	limit := effectiveWarnLimit(shields)
	if len(args) == 0 {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("> *Warning threshold:* %d strikes before auto-kick\n> *Set:* %swarnlimit <1-20>", limit, botPrefix()),
		})
	}
	n, err := strconv.Atoi(strings.TrimSpace(args[0]))
	if err != nil || n < 1 || n > 20 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%swarnlimit <1-20>`", botPrefix())})
	}
	if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "warn_limit", strconv.Itoa(n)); err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't update warning limit."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("⚠️ Group warning threshold set to *%d*.", n)})
}

func parseNormalizedCSVTokens(args []string, norm func(string) string) []string {
	joined := strings.Join(args, ",")
	var out []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(joined, ",") {
		val := norm(part)
		if val == "" {
			continue
		}
		if _, ok := seen[val]; ok {
			continue
		}
		seen[val] = struct{}{}
		out = append(out, val)
	}
	return out
}

func mergeUniqueTokens(existing, extra []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(extra))
	var out []string
	for _, item := range existing {
		if _, ok := seen[item]; !ok && item != "" {
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	for _, item := range extra {
		if _, ok := seen[item]; !ok && item != "" {
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

func removeTokens(existing, remove []string) []string {
	drop := make(map[string]struct{}, len(remove))
	for _, r := range remove {
		drop[r] = struct{}{}
	}
	var out []string
	for _, item := range existing {
		if _, ok := drop[item]; !ok {
			out = append(out, item)
		}
	}
	return out
}

func antiSpamCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return toggleShieldCmd(ctx, msg, args, reply, "anti_spam", "antispam", "Anti-Spam shield")
}

func antiStickerFloodCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return toggleShieldCmd(ctx, msg, args, reply, "anti_sticker_flood", "antistickerflood", "Anti-Sticker-Flood shield")
}

func antiRaidCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return toggleShieldCmd(ctx, msg, args, reply, "anti_raid", "antiraid", "Anti-Raid shield")
}

func antiDemoteCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return toggleShieldCmd(ctx, msg, args, reply, "anti_demote", "antidemote", "Anti-Demote guard")
}

func antiPromoteCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	return toggleShieldCmd(ctx, msg, args, reply, "anti_promote", "antipromote", "Anti-Promote guard")
}

func warnMemberCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	var targetJID string
	var reasonParts []string
	if len(msg.MentionedJIDs) > 0 {
		targetJID = msg.MentionedJIDs[0]
		for _, a := range args {
			if strings.HasPrefix(strings.TrimSpace(a), "@") {
				continue
			}
			reasonParts = append(reasonParts, a)
		}
	} else if msg.QuotedSender != "" {
		targetJID = msg.QuotedSender
		reasonParts = args
	} else if len(args) > 0 {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, args[0])
		if len(digits) >= 7 {
			targetJID = digits + "@s.whatsapp.net"
			reasonParts = args[1:]
		}
	}
	if targetJID == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%swarn @user [reason]` (or reply to a message)", botPrefix())})
	}
	userID := jidUser(targetJID)
	if userID == "" {
		return reply(ctx, command.Reply{Text: "Could not resolve that target user."})
	}
	if info.BotJID != "" && userID == jidUser(info.BotJID) {
		return reply(ctx, command.Reply{Text: "I cannot warn myself."})
	}
	if owner.IsAuthorized(false, targetJID, "") || isParticipantAdmin(info, targetJID) {
		return reply(ctx, command.Reply{Text: "Cannot warn group admins or bot owners."})
	}
	reason := strings.TrimSpace(strings.Join(reasonParts, " "))
	warnLimit := maxStickerStrikes
	if shields, serr := msg.ModerationStore.GetShields(ctx, msg.Chat); serr == nil {
		warnLimit = effectiveWarnLimit(shields)
	}
	strikes, err := msg.ModerationStore.AddStrike(ctx, msg.Chat, userID)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Failed to record warning."})
	}
	reasonSuffix := ""
	if reason != "" {
		reasonSuffix = fmt.Sprintf("\nReason: _%s_", reason)
	}
	if strikes >= warnLimit {
		if !isBotAdmin(info) {
			return reply(ctx, command.Reply{
				Text:     fmt.Sprintf("⚠️ @%s reached *%d/%d* warnings!%s\n_(Make bot admin to auto-remove at limit.)_", userID, strikes, warnLimit, reasonSuffix),
				Mentions: []string{targetJID},
			})
		}
		if err := reply(ctx, command.Reply{
			Text:     fmt.Sprintf("🚫 @%s reached *%d/%d* warnings — removing from the group.%s", userID, strikes, warnLimit, reasonSuffix),
			Mentions: []string{targetJID},
		}); err != nil {
			return err
		}
		if err := msg.GroupService.UpdateParticipants(ctx, msg.Chat, []string{targetJID}, command.ParticipantRemove); err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Warn recorded (%d/%d), but couldn't remove user: %v", strikes, warnLimit, err)})
		}
		_ = msg.ModerationStore.ResetStrikes(ctx, msg.Chat, userID)
		return nil
	}
	return reply(ctx, command.Reply{
		Text:     fmt.Sprintf("⚠️ @%s has been warned (*%d/%d*).%s", userID, strikes, warnLimit, reasonSuffix),
		Mentions: []string{targetJID},
	})
}

func antiTagCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		s, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
		if err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't load anti-tag settings."})
		}
		lim := s.AntiTagLimit
		if lim < 2 {
			lim = 10
		}
		mode := s.AntiTagMode
		if mode == "" {
			mode = "warn"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"🏷️ *Anti-Tag Shield*\n> *Status:* %s\n> *Mention Limit:* %d\n> *Mode:* %s\n\nUsage:\n• `%[4]santitag on|off`\n• `%[4]santitag limit <2-100>`\n• `%[4]santitag mode warn|delete|kick`",
				boolLabel(s.AntiTag, "ON", "OFF"), lim, mode, p,
			),
		})
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_tag", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Tag setting."})
		}
		return reply(ctx, command.Reply{Text: "🏷️ *Anti-Tag* turned *ON*."})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_tag", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Tag setting."})
		}
		return reply(ctx, command.Reply{Text: "🏷️ *Anti-Tag* turned *OFF*."})
	case "limit", "max":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santitag limit <2-100>`", p)})
		}
		n, err := strconv.Atoi(strings.TrimSpace(args[1]))
		if err != nil || n < 2 || n > 100 {
			return reply(ctx, command.Reply{Text: "Mention limit must be between 2 and 100."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_tag_limit", strconv.Itoa(n)); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Tag limit."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🏷️ Anti-Tag mention limit set to *%d*.", n)})
	case "mode":
		if len(args) < 2 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santitag mode <warn|delete|kick>`", p)})
		}
		m := strings.ToLower(strings.TrimSpace(args[1]))
		if m != "warn" && m != "delete" && m != "kick" {
			return reply(ctx, command.Reply{Text: "Mode must be `warn`, `delete`, or `kick`."})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_tag_mode", m); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Tag mode."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🏷️ Anti-Tag mode set to *%s*.", m)})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santitag <on|off|status|limit <n>|mode warn|delete|kick>`", p)})
	}
}

func antiForeignCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	p := botPrefix()
	s, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load Anti-Foreign settings."})
	}
	if len(args) == 0 || strings.EqualFold(args[0], "status") || strings.EqualFold(args[0], "list") {
		codes := "_none configured_"
		if len(s.AntiForeignAllow) > 0 {
			codes = "+" + strings.Join(s.AntiForeignAllow, ", +")
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"🌍 *Anti-Foreign Guard*\n> *Status:* %s\n> *Allowed Country Codes:* %s\n\nUsage:\n• `%[3]santiforeign allow <codes...>` (e.g. `1 44 91`)\n• `%[3]santiforeign del <codes...>`\n• `%[3]santiforeign on|off`",
				boolLabel(s.AntiForeign, "ON", "OFF"), codes, p,
			),
		})
	}
	normCode := func(raw string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, raw)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "on", "enable", "true":
		if len(s.AntiForeignAllow) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Add at least one allowed country code first: `%santiforeign allow 1 91`", p)})
		}
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_foreign", "1"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Foreign setting."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🌍 *Anti-Foreign* turned *ON* (allowed: +%s).", strings.Join(s.AntiForeignAllow, ", +"))})
	case "off", "disable", "false":
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_foreign", "0"); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update Anti-Foreign setting."})
		}
		return reply(ctx, command.Reply{Text: "🌍 *Anti-Foreign* turned *OFF*."})
	case "allow", "add":
		tokens := parseNormalizedCSVTokens(args[1:], normCode)
		if len(tokens) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiforeign allow <country_codes...>` (e.g. `1 44 91`)", p)})
		}
		merged := mergeUniqueTokens(s.AntiForeignAllow, tokens)
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_foreign_allow", strings.Join(merged, ",")); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't save allowed country codes."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🌍 Allowed country codes: +%s", strings.Join(merged, ", +"))})
	case "del", "remove", "rm":
		tokens := parseNormalizedCSVTokens(args[1:], normCode)
		if len(tokens) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiforeign del <country_codes...>`", p)})
		}
		remaining := removeTokens(s.AntiForeignAllow, tokens)
		if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_foreign_allow", strings.Join(remaining, ",")); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't update allowed country codes."})
		}
		if len(remaining) == 0 {
			_ = msg.ModerationStore.SetShield(ctx, msg.Chat, "anti_foreign", "0")
			return reply(ctx, command.Reply{Text: "🌍 Cleared all country codes and turned Anti-Foreign *OFF*."})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🌍 Remaining country codes: +%s", strings.Join(remaining, ", +"))})
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%santiforeign <on|off|status|allow <codes...>|del <codes...>>`", p)})
	}
}

func toggleShieldCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, field, cmdName, label string) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: %s%s <on|off>", botPrefix(), cmdName)})
	}
	var val string
	var state string
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "on", "enable", "true":
		val = "1"
		state = "ON"
	case "off", "disable", "false":
		val = "0"
		state = "OFF"
	default:
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: %s%s <on|off>", botPrefix(), cmdName)})
	}
	if err := msg.ModerationStore.SetShield(ctx, msg.Chat, field, val); err != nil {
		slog.Error("set group shield", "field", field, "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't update shield setting."})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("*%s* turned *%s*.", label, state)})
}

func shieldsStatusCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); !ok || err != nil {
		return err
	}
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Moderation storage is unavailable right now."})
	}
	s, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load group shield settings."})
	}
	tagLim := s.AntiTagLimit
	if tagLim < 2 {
		tagLim = 10
	}
	tagMode := s.AntiTagMode
	if tagMode == "" {
		tagMode = "warn"
	}
	return reply(ctx, command.Reply{
		Text: fmt.Sprintf(
			"*GROUP SHIELDS*\n%s\n\n"+
				"> *Anti-Loud:* %s (%.1f dB)\n"+
				"> *Anti-Link:* %s _(mode: %s · allow: %d · block: %d)_\n"+
				"> *Anti-Word:* %s _(mode: %s · words: %d · preset: %s)_\n"+
				"> *Anti-Status:* %s _(mode: %s)_\n"+
				"> *Anti-Tag:* %s _(limit: %d · mode: %s)_\n"+
				"> *Anti-Foreign:* %s _(codes: %d)_\n"+
				"> *Anti-Demote:* %s · *Anti-Promote:* %s\n"+
				"> *Anti-Spam:* %s (>%d msgs/%ds)\n"+
				"> *Sticker Flood:* %s (>%d stk/%ds)\n"+
				"> *Anti-Raid:* %s (≥5 joins/10s)\n"+
				"> *Warn Limit:* %d strikes",
			helpMenuRule,
			boolLabel(s.AntiLoud, "ON", "OFF"), s.AntiLoudDB,
			boolLabel(s.AntiLink, "ON", "OFF"), s.AntiLinkMode, len(s.AntiLinkAllow), len(s.AntiLinkBlock),
			boolLabel(s.AntiWord, "ON", "OFF"), s.AntiWordMode, len(s.AntiWordList), boolLabel(s.AntiWordPreset, "ON", "OFF"),
			boolLabel(s.AntiStatus, "ON", "OFF"), s.AntiStatusMode,
			boolLabel(s.AntiTag, "ON", "OFF"), tagLim, tagMode,
			boolLabel(s.AntiForeign, "ON", "OFF"), len(s.AntiForeignAllow),
			boolLabel(s.AntiDemote, "ON", "OFF"), boolLabel(s.AntiPromote, "ON", "OFF"),
			boolLabel(s.AntiSpam, "ON", "OFF"), spamMessageLimit, floodWindowSeconds,
			boolLabel(s.AntiStickerFlood, "ON", "OFF"), floodStickerLimit, floodWindowSeconds,
			boolLabel(s.AntiRaid, "ON", "OFF"),
			effectiveWarnLimit(s),
		),
	})
}
