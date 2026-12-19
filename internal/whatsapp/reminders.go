package whatsapp

import (
	"context"
	"fmt"
	"image"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/shared"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"google.golang.org/protobuf/proto"
)

func (b *Bot) dispatchDueReminders(ctx context.Context) {
	if b == nil || b.moderation == nil || b.client == nil || !b.client.IsConnected() {
		return
	}
	b.dispatchDueScheduledActions(ctx)
 b.dispatchRules(ctx)
	reminders, err := b.moderation.PopDueReminders(ctx, time.Now().Unix(), 20)
	if err != nil {
		if b.logger != nil {
			b.logger.Warn("pop due reminders", "error", err)
		}
		return
	}
	for _, r := range reminders {
		if cfg, err := b.moderation.GetGroupConfig(ctx, r.ChatJID); err == nil && !cfg.BotEnabled {
			if b.logger != nil {
				b.logger.Debug("skipping reminder for disabled chat", "id", r.ID, "chat", r.ChatJID)
			}
			continue
		}
		chatJID, err := types.ParseJID(r.ChatJID)
		if err != nil || chatJID.IsEmpty() {
			if b.logger != nil {
				b.logger.Warn("invalid reminder chat jid", "id", r.ID, "chat", r.ChatJID, "error", err)
			}
			continue
		}
		var bld strings.Builder
		bld.WriteString("⏰ *Reminder*")
		var mentions []string
		if creator := strings.TrimSpace(r.CreatorJID); creator != "" {
			if cj, err := types.ParseJID(creator); err == nil && cj.User != "" {
				bld.WriteString(" for @")
				bld.WriteString(cj.User)
				mentions = append(mentions, cj.String())
			}
		}
		bld.WriteString("\n\n")
		bld.WriteString(strings.TrimSpace(r.Text))
		if r.IntervalSec > 0 {
			bld.WriteString(fmt.Sprintf("\n\n_Repeats every %s_", formatReminderInterval(r.IntervalSec)))
		}
		ext := &waE2E.ExtendedTextMessage{
			Text: proto.String(bld.String()),
		}
		if len(mentions) > 0 {
			ext.ContextInfo = &waE2E.ContextInfo{MentionedJID: mentions}
		}

		if r.MediaScopeKey != "" {
			if staged, ok, lerr := b.moderation.LoadStage(ctx, r.MediaScopeKey); lerr == nil && ok && len(staged.Data) > 0 {
				sentMedia := b.sendReminderMedia(ctx, chatJID, bld.String(), mentions, staged)
				if r.IntervalSec <= 0 {
					_ = b.moderation.ClearStage(ctx, r.MediaScopeKey)
				}
				if sentMedia {
					continue
				}
			} else if r.IntervalSec <= 0 {
				_ = b.moderation.ClearStage(ctx, r.MediaScopeKey)
			}
		}

		sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err = b.client.SendMessage(sendCtx, chatJID, &waE2E.Message{ExtendedTextMessage: ext})
		cancel()
		if err != nil && b.logger != nil {
			b.logger.Warn("send due reminder", "id", r.ID, "chat", r.ChatJID, "error", err)
		}
	}
}

func (b *Bot) sendReminderMedia(ctx context.Context, chatJID types.JID, caption string, mentions []string, staged command.StagedMedia) bool {
	sendCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	var msg *waE2E.Message
	var err error
	switch staged.Kind {
	case command.MediaImage:
		msg, err = b.encodeImageReply(sendCtx, command.ImageReply{
			Data:     staged.Data,
			MIMEType: staged.MIMEType,
			Caption:  caption,
			Mentions: mentions,
		}, nil)
	case command.MediaVideo:
		msg, err = b.encodeVideoReply(sendCtx, command.VideoReply{
			Data:     staged.Data,
			Caption:  caption,
			Mentions: mentions,
		}, nil)
	case command.MediaAudio:
		_, _ = b.client.SendMessage(sendCtx, chatJID, &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(caption),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		})
		msg, err = b.encodeAudioReply(sendCtx, command.AudioReply{
			Data:     staged.Data,
			MIMEType: staged.MIMEType,
		}, nil)
	case command.MediaSticker:
		_, _ = b.client.SendMessage(sendCtx, chatJID, &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(caption),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		})
		msg, err = b.encodeSticker(sendCtx, command.Sticker{
			Data:     staged.Data,
			MIMEType: staged.MIMEType,
			Animated: staged.Animated,
		}, nil)
	default:
		return false
	}
	if err != nil || msg == nil {
		if b.logger != nil && err != nil {
			b.logger.Warn("encode due reminder media", "chat", chatJID.String(), "kind", staged.Kind, "error", err)
		}
		return false
	}
	if _, sendErr := b.client.SendMessage(sendCtx, chatJID, msg); sendErr != nil {
		if b.logger != nil {
			b.logger.Warn("send due reminder media", "chat", chatJID.String(), "kind", staged.Kind, "error", sendErr)
		}
		return false
	}
	return true
}

func formatReminderInterval(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d%(7*24*time.Hour) == 0:
		return fmt.Sprintf("%dw", d/(7*24*time.Hour))
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	default:
		return d.String()
	}
}

func (b *Bot) dispatchDueScheduledActions(ctx context.Context) {
	schedStore, ok := b.moderation.(command.ScheduledActionStore)
	if !ok {
		return
	}
	actions, err := schedStore.PopDueScheduledActions(ctx, time.Now().Unix(), 20)
	if err != nil {
		if b.logger != nil {
			b.logger.Warn("pop due scheduled actions", "error", err)
		}
		return
	}
	for _, a := range actions {
		if cfg, err := b.moderation.GetGroupConfig(ctx, a.GroupJID); err == nil && !cfg.BotEnabled {
			continue
		}
		chatJID, err := types.ParseJID(a.GroupJID)
		if err != nil || chatJID.IsEmpty() {
			continue
		}
		switch a.Action {
		case "mute":
			if b.groups == nil {
				continue
			}
			if err := b.groups.SetAnnounce(ctx, a.GroupJID, true); err != nil {
				if b.logger != nil {
					b.logger.Warn("scheduled mute failed", "group", a.GroupJID, "error", err)
				}
				continue
			}
			_, _, _, _ = b.sender.Send(ctx, chatJID, &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{
					Text: proto.String("🔒 Group muted (scheduled)."),
				},
			})
		case "unmute":
			if b.groups == nil {
				continue
			}
			if err := b.groups.SetAnnounce(ctx, a.GroupJID, false); err != nil {
				if b.logger != nil {
					b.logger.Warn("scheduled unmute failed", "group", a.GroupJID, "error", err)
				}
				continue
			}
			_, _, _, _ = b.sender.Send(ctx, chatJID, &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{
					Text: proto.String("🔓 Group unmuted (scheduled)."),
				},
			})
		case "top_daily", "top_weekly":
			b.sendScheduledTopDigest(ctx, chatJID, a.GroupJID, a.Action)
		}
	}
}

func (b *Bot) sendScheduledTopDigest(ctx context.Context, chatJID types.JID, groupJID, action string) {
	entries, totalMsgs, totalStickers, err := b.moderation.GetTopActivity(ctx, groupJID, 7)
	if err != nil || len(entries) == 0 {
		return
	}
	groupName := groupJID
	var groupIcon image.Image
	if b.groups != nil {
		if info, gerr := b.groups.GetInfo(ctx, groupJID); gerr == nil && strings.TrimSpace(info.Name) != "" {
			groupName = info.Name
		}
	}
	if b.welcomeService != nil {
		groupIcon = b.welcomeService.FetchGroupIcon(ctx, groupJID)
	}
	themeMode := "dark"
	if cfg, err := b.moderation.GetGroupConfig(ctx, groupJID); err == nil && cfg.WelcomeTheme != "" {
		themeMode = cfg.WelcomeTheme
	}
	label := "Daily"
	if action == "top_weekly" {
		label = "Weekly"
	}
	cardEntries := make([]welcomecard.LeaderboardEntry, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSpace(e.DisplayName)
		if b.welcomeService != nil {
			if resolved := strings.TrimSpace(b.welcomeService.ResolvePublicName(ctx, groupJID, e.UserJID, name)); resolved != "" && resolved != "New Member" {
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
	}
	caption := fmt.Sprintf("📊 *%s Group Activity Digest — %s*\n_%d messages · %d stickers tracked_", label, groupName, totalMsgs, totalStickers)
	if release, slotErr := shared.AcquireRenderSlot(ctx); slotErr == nil {
		jpegData, thumbData, w, h, renderErr := welcomecard.GenerateLeaderboardJPEG(welcomecard.LeaderboardOptions{
			GroupName:     groupName,
			GroupIcon:     groupIcon,
			TotalMessages: totalMsgs,
			TotalStickers: totalStickers,
			Entries:       cardEntries,
			ThemeMode:     themeMode,
		})
		release()
		if renderErr == nil && len(jpegData) > 0 {
			if imgMsg, encErr := b.encodeImageReply(ctx, command.ImageReply{
				Data:     jpegData,
				Thumb:    thumbData,
				MIMEType: "image/jpeg",
				Width:    uint32(w),
				Height:   uint32(h),
				Caption:  caption,
			}, nil); encErr == nil && imgMsg != nil {
				_, _, _, _ = b.sender.Send(ctx, chatJID, imgMsg)
				return
			}
		}
	}
	var fallback strings.Builder
	fallback.WriteString(caption)
	for i, ce := range cardEntries {
		fmt.Fprintf(&fallback, "\n%d. *%s* — %d msgs (%d stickers)", i+1, ce.Name, ce.Messages, ce.Stickers)
	}
	_, _, _, _ = b.sender.Send(ctx, chatJID, &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(fallback.String()),
		},
	})
}
