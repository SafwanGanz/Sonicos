package whatsapp

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/streaming"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (b *Bot) enqueueStatusBroadcast(evt *events.Message) {
	if evt == nil || evt.Message == nil || evt.Info.IsFromMe || evt.UnavailableRequestID != "" {
		return
	}
	cfg := privacy.Default().Config()
	if !cfg.AutoStatusView && !cfg.AutoStatusLike {
		return
	}
	// Skip historical offline-sync statuses from before connect.
	b.syncMu.RLock()
	acceptAfter := b.acceptAfter
	b.syncMu.RUnlock()
	if !acceptAfter.IsZero() && !evt.Info.Timestamp.IsZero() &&
		evt.Info.Timestamp.UTC().Before(acceptAfter.Truncate(time.Second).Add(-incomingSkewTolerance)) {
		return
	}

	if b.statusCh == nil {
		return
	}
	select {
	case b.statusCh <- evt:
	default:
		if b.logger != nil {
			b.logger.Debug("status broadcast queue full; dropping status", "sender", evt.Info.Sender.String(), "id", evt.Info.ID)
		}
	}
}

func (b *Bot) runStatusWorker(ctx context.Context) {
	if b.statusCh == nil {
		return
	}
	seen := make(map[string]time.Time)
	for {
		select {
		case <-ctx.Done():
			return
		case evt := <-b.statusCh:
			if evt == nil || evt.Info.ID == "" {
				continue
			}
			now := b.currentTime()
			for k, exp := range seen {
				if now.After(exp) {
					delete(seen, k)
				}
			}
			statusKey := evt.Info.Sender.ToNonAD().String() + "|" + string(evt.Info.ID)
			if exp, ok := seen[statusKey]; ok && now.Before(exp) {
				continue
			}
			seen[statusKey] = now.Add(6 * time.Hour)

			// Paced 2-6s human-like delay before viewing/reacting to statuses.
			delay := time.Duration(2000+rand.IntN(4000)) * time.Millisecond
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			cfg := privacy.Default().Config()
			if !cfg.AutoStatusView && !cfg.AutoStatusLike {
				continue
			}
			if b.client == nil || !b.client.IsConnected() {
				continue
			}

			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			if cfg.AutoStatusView {
				if err := b.client.MarkRead(sctx, []types.MessageID{evt.Info.ID}, evt.Info.Timestamp, types.StatusBroadcastJID, evt.Info.Sender); err != nil && b.logger != nil {
					b.logger.Debug("auto status view failed", "sender", evt.Info.Sender.String(), "id", evt.Info.ID, "error", err)
				}
			}
			if cfg.AutoStatusLike && len(cfg.AutoStatusEmojis) > 0 {
				emoji := cfg.AutoStatusEmojis[rand.IntN(len(cfg.AutoStatusEmojis))]
				reactMsg := b.client.BuildReaction(types.StatusBroadcastJID, evt.Info.Sender, evt.Info.ID, emoji)
				if _, err := b.client.SendMessage(sctx, evt.Info.Sender.ToNonAD(), reactMsg); err != nil && b.logger != nil {
					b.logger.Debug("auto status react failed", "sender", evt.Info.Sender.String(), "id", evt.Info.ID, "error", err)
				}
			}
			cancel()
		}
	}
}

func isRevokeProtocolMessage(evt *events.Message) (targetChat, targetMsgID string, ok bool) {
	if evt == nil || evt.Message == nil {
		return "", "", false
	}
	unwrapped := unwrapMessage(evt.Message, 0)
	if unwrapped == nil {
		return "", "", false
	}
	protoMsg := unwrapped.GetProtocolMessage()
	if protoMsg == nil || protoMsg.GetType() != waE2E.ProtocolMessage_REVOKE || protoMsg.GetKey() == nil {
		return "", "", false
	}
	msgID := strings.TrimSpace(protoMsg.GetKey().GetID())
	if msgID == "" {
		return "", "", false
	}
	chat := evt.Info.Chat.ToNonAD().String()
	if rk := strings.TrimSpace(protoMsg.GetKey().GetRemoteJID()); rk != "" {
		if parsed, err := types.ParseJID(rk); err == nil && !parsed.IsEmpty() {
			chat = parsed.ToNonAD().String()
		}
	}
	return chat, msgID, true
}

func isEditProtocolMessage(evt *events.Message) (targetChat, targetMsgID, newText string, ok bool) {
	if evt == nil || evt.Message == nil {
		return "", "", "", false
	}
	unwrapped := unwrapMessage(evt.Message, 0)
	if unwrapped == nil {
		return "", "", "", false
	}
	protoMsg := unwrapped.GetProtocolMessage()
	if protoMsg == nil || protoMsg.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || protoMsg.GetKey() == nil {
		return "", "", "", false
	}
	msgID := strings.TrimSpace(protoMsg.GetKey().GetID())
	if msgID == "" {
		return "", "", "", false
	}
	chat := evt.Info.Chat.ToNonAD().String()
	if rk := strings.TrimSpace(protoMsg.GetKey().GetRemoteJID()); rk != "" {
		if parsed, err := types.ParseJID(rk); err == nil && !parsed.IsEmpty() {
			chat = parsed.ToNonAD().String()
		}
	}
	editedText := extractText(protoMsg.GetEditedMessage())
	return chat, msgID, editedText, true
}

func (b *Bot) rememberViewOnce(ctx context.Context, evt *events.Message) {
	if b == nil || b.voCache == nil || evt == nil {
		return
	}
	if !isViewOnceEvent(evt) {
		return
	}
	msg := evt.Message
	if msg == nil {
		msg = unwrapMessage(evt.RawMessage, 0)
	}
	if msg == nil {
		return
	}
	_, chatAlt := resolveAltJIDs(b.client, evt)
	b.voCache.Remember(ctx, b.moderation, evt.Info.Chat.ToNonAD().String(), chatAlt, string(evt.Info.ID), msg, true)
}

func (b *Bot) handleUndecryptableMessage(ctx context.Context, evt *events.UndecryptableMessage) {
	if b == nil || evt == nil {
		return
	}
	if evt.IsUnavailable && evt.UnavailableType == events.UnavailableTypeViewOnce {
		chat := evt.Info.Chat.ToNonAD().String()
		_, chatAlt := resolveAltJIDsFromInfo(b.client, evt.Info)
		if b.voCache != nil {
			b.voCache.MarkUnavailable(ctx, b.moderation, chat, chatAlt, string(evt.Info.ID))
		}
		if b.logger != nil {
			b.logger.Warn("WhatsApp withheld view-once message from companion device",
				"chat", chat,
				"sender", evt.Info.Sender.ToNonAD().String(),
				"message_id", string(evt.Info.ID),
				"unavailable_type", string(evt.UnavailableType),
			)
		}
		return
	}
	if b.logger != nil {
		b.logger.Warn("received undecryptable WhatsApp message",
			"chat", evt.Info.Chat.ToNonAD().String(),
			"sender", evt.Info.Sender.ToNonAD().String(),
			"message_id", string(evt.Info.ID),
			"unavailable", evt.IsUnavailable,
			"unavailable_type", string(evt.UnavailableType),
		)
	}
}

func (b *Bot) handlePlaceholderResend(ctx context.Context, evt *events.Message) {
	if b == nil || evt == nil || evt.Info.Chat == types.StatusBroadcastJID || evt.Info.Chat.IsBroadcastList() {
		return
	}
	b.rememberViewOnce(ctx, evt)
	if !b.isMessageWithinLiveWindow(evt) {
		return
	}
	b.observeMessageForPrivacy(ctx, evt)
	if evt.Info.Timestamp.IsZero() {
		return
	}
	if age := b.currentTime().Sub(evt.Info.Timestamp.UTC()); age > placeholderCommandMaxAge {
		return
	}
	if _, _, isRevoke := isRevokeProtocolMessage(evt); isRevoke {
		return
	}
	if _, _, _, isEdit := isEditProtocolMessage(evt); isEdit {
		return
	}
	if isNonActionableProtocolEvent(evt) {
		return
	}
	// Recover live commands that initially failed decryption and were resent by
	// the primary phone via PLACEHOLDER_MESSAGE_RESEND. Clear the resend/web
	// markers on a copy so DecodeMessage accepts it; durable queue / idempotency
	// still deduplicates by (chat_jid, message_id) if a normal retry already ran.
	liveEvt := *evt
	liveEvt.UnavailableRequestID = ""
	liveEvt.SourceWebMsg = nil
	b.deliverMessage(ctx, &liveEvt)
}

type fallbackMediaSource struct {
	primary  command.MediaSource
	fallback command.MediaSource
}

func (f *fallbackMediaSource) Download(ctx context.Context) (command.Attachment, error) {
	if f.primary != nil {
		if att, err := f.primary.Download(ctx); err == nil && len(att.Data) > 0 {
			return att, nil
		} else if f.fallback == nil {
			return command.Attachment{}, err
		}
	}
	if f.fallback != nil {
		return f.fallback.Download(ctx)
	}
	return command.Attachment{}, fmt.Errorf("media source unavailable")
}

func (b *Bot) hydrateQuotedViewOnce(ctx context.Context, msg *command.Message) {
	if b == nil || msg == nil || msg.QuotedMessageID == "" {
		return
	}
	if msg.QuotedMedia == nil && b.voCache != nil {
		if cached, ok := b.voCache.Lookup(ctx, b.moderation, msg.Chat, msg.ChatAlt, msg.QuotedMessageID); ok && cached != nil {
			if src := newDownloadableDirectMediaSource(b.client, cached); src != nil {
				msg.QuotedMedia = src
				if msg.MediaSource == nil {
					msg.MediaSource = src
				}
			}
			if strings.TrimSpace(msg.QuotedText) == "" {
				msg.QuotedText = extractText(cached)
			}
			msg.QuotedViewOnce = true
		}
	}
	// Attach cached bytes fallback from anti-delete cache if CDN media was already purged after viewing.
	var cachedBytes command.MediaSource
	for _, chatKey := range []string{msg.Chat, msg.ChatAlt} {
		if chatKey == "" {
			continue
		}
		if entry, ok := privacy.Default().Cache().Peek(chatKey, msg.QuotedMessageID); ok && len(entry.MediaData) > 0 {
			cachedBytes = &staticAttachmentSource{
				att: command.Attachment{
					Kind:     entry.MediaKind,
					MIMEType: entry.MediaMIMEType,
					Data:     entry.MediaData,
				},
			}
			break
		}
	}
	if cachedBytes != nil {
		if msg.QuotedMedia == nil {
			msg.QuotedMedia = cachedBytes
		} else {
			msg.QuotedMedia = &fallbackMediaSource{primary: msg.QuotedMedia, fallback: cachedBytes}
		}
		if msg.MediaSource == nil {
			msg.MediaSource = msg.QuotedMedia
		}
	}
	if msg.QuotedMedia == nil && b.voCache != nil && b.voCache.WasUnavailable(ctx, b.moderation, msg.Chat, msg.ChatAlt, msg.QuotedMessageID) {
		msg.QuotedViewOnceUnavailable = true
		msg.QuotedViewOnce = true
	}
}

func (b *Bot) observeMessageForPrivacy(ctx context.Context, evt *events.Message) {
	if evt == nil || evt.Message == nil || evt.Info.IsFromMe {
		return
	}
	chatJID := evt.Info.Chat.ToNonAD().String()
	_, chatAlt := resolveAltJIDs(b.client, evt)
	mgr := privacy.Default()
	antiDeleteTarget := mgr.ResolveAntiDeleteTarget(chatJID, chatAlt)
	antiEditTarget := mgr.ResolveAntiEditTarget(chatJID, chatAlt)
	autoVVTarget := mgr.ResolveAutoVVTarget(chatJID, chatAlt)
	cacheNeeded := (antiDeleteTarget != "" && antiDeleteTarget != "off") || (antiEditTarget != "" && antiEditTarget != "off")
	vvNeeded := autoVVTarget != "" && autoVVTarget != "off" && isViewOnceEvent(evt)
	if !cacheNeeded && !vvNeeded {
		return
	}

	if b.privacySem != nil {
		select {
		case b.privacySem <- struct{}{}:
		default:
			if b.logger != nil {
				b.logger.Debug("privacy worker busy; skipping async capture", "chat", evt.Info.Chat.String(), "id", evt.Info.ID)
			}
			// Still cache synchronous text quickly so text anti-delete isn't skipped under media load.
			if cacheNeeded {
				if txt := extractText(evt.Message); txt != "" {
					privacy.Default().Cache().Put(privacy.CachedMessage{
						ChatJID:    evt.Info.Chat.ToNonAD().String(),
						MessageID:  string(evt.Info.ID),
						SenderJID:  evt.Info.Sender.ToNonAD().String(),
						SenderName: strings.TrimSpace(evt.Info.PushName),
						Group:      evt.Info.IsGroup,
						Text:       txt,
						Timestamp:  evt.Info.Timestamp,
					})
				}
			}
			return
		}
	}

	go func() {
		if b.privacySem != nil {
			defer func() { <-b.privacySem }()
		}
		pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		var att command.Attachment
		var hasAtt bool
		if src := newDownloadableDirectMediaSource(b.client, evt.Message); src != nil {
			if dl, err := src.Download(pctx); err == nil && len(dl.Data) > 0 {
				att = dl
				hasAtt = true
			}
		}

		if cacheNeeded {
			entry := privacy.CachedMessage{
				ChatJID:         evt.Info.Chat.ToNonAD().String(),
				MessageID:       string(evt.Info.ID),
				SenderJID:       evt.Info.Sender.ToNonAD().String(),
				SenderName:      strings.TrimSpace(evt.Info.PushName),
				Group:           evt.Info.IsGroup,
				Text:            extractText(evt.Message),
				Timestamp:       evt.Info.Timestamp,
				StickerAnimated: hasAtt && att.Kind == command.MediaSticker && bytes.Contains(att.Data, []byte("ANIM")),
			}
			if hasAtt {
				entry.MediaKind = att.Kind
				entry.MediaMIMEType = att.MIMEType
				entry.MediaData = att.Data
			}
			if entry.Text != "" || len(entry.MediaData) > 0 {
				privacy.Default().Cache().Put(entry)
			}
		}

		if vvNeeded && hasAtt {
			b.forwardViewOnceMedia(pctx, evt, autoVVTarget, extractText(evt.Message), att)
		}
	}()
}

func (b *Bot) handleIncomingRevoke(ctx context.Context, evt *events.Message, targetChat, targetMsgID string) {
	_, chatAlt := resolveAltJIDs(b.client, evt)
	antiDeleteTarget := privacy.Default().ResolveAntiDeleteTarget(targetChat, chatAlt)
	if antiDeleteTarget == "" || antiDeleteTarget == "off" {
		return
	}
	cache := privacy.Default().Cache()
	if cache.IsBotRevoked(targetChat, targetMsgID) {
		return
	}
	if !cache.TryMarkRevokeHandled(targetChat, targetMsgID) {
		return
	}
	entry, ok := cache.Pop(targetChat, targetMsgID)
	if !ok {
		return
	}

	destJID, destOk := b.resolvePrivacyTargetJID(antiDeleteTarget, targetChat)
	if !destOk || b.client == nil {
		return
	}

	rawSender := entry.SenderJID
	if rawSender == "" {
		rawSender = evt.Info.Sender.ToNonAD().String()
	}
	mentionJID, mentionUser := b.resolvePrivacyMention(ctx, destJID, rawSender, "")
	if mentionUser == "" {
		mentionUser = stripJIDUser(rawSender)
	}
	who := "@" + mentionUser
	if entry.SenderName != "" && !entry.Group {
		who = fmt.Sprintf("%s (+%s)", entry.SenderName, mentionUser)
	}
	header := fmt.Sprintf("🗑️ *Deleted Message Recovered*\nFrom: %s", who)
	if entry.Group {
		chatTitle := targetChat
		if b.groups != nil {
			if info, err := b.groups.GetInfo(ctx, targetChat); err == nil && strings.TrimSpace(info.Name) != "" {
				chatTitle = info.Name
			}
		}
		header += fmt.Sprintf("\nGroup: *%s*", chatTitle)
	}
	if entry.Text != "" {
		header += "\n\n" + entry.Text
	}

	var mentions []string
	if mentionJID != "" {
		mentions = []string{mentionJID}
	}

	sendCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	if len(entry.MediaData) == 0 {
		msg := &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(header),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		}
		_, _, _, _ = b.sender.Send(sendCtx, destJID, msg)
		return
	}

	b.sendRecoveredMedia(sendCtx, destJID, header, mentions, command.Attachment{
		Kind:     entry.MediaKind,
		MIMEType: entry.MediaMIMEType,
		Data:     entry.MediaData,
	}, entry.StickerAnimated)
}

func (b *Bot) handleIncomingEdit(ctx context.Context, evt *events.Message, targetChat, targetMsgID, newText string) {
	if evt == nil || evt.Info.IsFromMe || b.client == nil {
		return
	}
	_, chatAlt := resolveAltJIDs(b.client, evt)
	antiEditTarget := privacy.Default().ResolveAntiEditTarget(targetChat, chatAlt)
	if antiEditTarget == "" || antiEditTarget == "off" {
		return
	}
	newText = strings.TrimSpace(newText)
	if newText == "" {
		return
	}
	prev, ok := privacy.Default().Cache().UpdateText(targetChat, targetMsgID, newText)
	if !ok {
		return
	}
	oldText := strings.TrimSpace(prev.Text)
	if oldText == "" || oldText == newText {
		return
	}
	destJID, destOk := b.resolvePrivacyTargetJID(antiEditTarget, targetChat)
	if !destOk {
		return
	}

	rawSender := prev.SenderJID
	if rawSender == "" {
		rawSender = evt.Info.Sender.ToNonAD().String()
	}
	mentionJID, mentionUser := b.resolvePrivacyMention(ctx, destJID, rawSender, "")
	if mentionUser == "" {
		mentionUser = stripJIDUser(rawSender)
	}
	who := "@" + mentionUser
	if prev.SenderName != "" && !prev.Group {
		who = fmt.Sprintf("%s (+%s)", prev.SenderName, mentionUser)
	}
	var bld strings.Builder
	fmt.Fprintf(&bld, "✏️ *Edited Message Captured*\nFrom: %s", who)
	if prev.Group {
		chatTitle := targetChat
		if b.groups != nil {
			if info, err := b.groups.GetInfo(ctx, targetChat); err == nil && strings.TrimSpace(info.Name) != "" {
				chatTitle = info.Name
			}
		}
		fmt.Fprintf(&bld, "\nGroup: *%s*", chatTitle)
	}
	fmt.Fprintf(&bld, "\n\n*Before:*\n%s\n\n*After:*\n%s", oldText, newText)

	var mentions []string
	if mentionJID != "" {
		mentions = []string{mentionJID}
	}
	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	msg := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String(bld.String()),
			ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
		},
	}
	_, _, _, _ = b.sender.Send(sendCtx, destJID, msg)
}

func (b *Bot) handleIncomingCallOffer(ctx context.Context, evt *events.CallOffer) {
	if b == nil || b.client == nil || evt == nil {
		return
	}
	if streaming.BusyForCall(evt.CallID) {
		if !evt.GroupJID.IsEmpty() && b.sender != nil {
			busyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			_, _, _, err := b.sender.Send(busyCtx, evt.GroupJID.ToNonAD(), &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(streaming.BusyMessage())},
			})
			if err != nil && b.logger != nil {
				b.logger.Warn("busy call reply failed", "group", evt.GroupJID.String(), "call_id", evt.CallID, "error", err)
			}
		}
		return
	}
	cfg := privacy.Default().Config()
	callFrom := evt.CallCreator
	if callFrom.IsEmpty() {
		callFrom = evt.From
	}
	if callFrom.IsEmpty() {
		return
	}
	if !cfg.AntiCallEnabled {
		if b.logger != nil {
			b.logger.Info("📞 incoming call",
				"from", callFrom.String(),
				"to", callLogTo(b, evt.BasicCallMeta),
				"call_id", evt.CallID,
			)
		}
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := b.client.RejectCall(callCtx, callFrom, evt.CallID); err != nil {
		if b.logger != nil {
			b.logger.Error("❌ call rejection failed",
				"from", callFrom.String(),
				"to", callLogTo(b, evt.BasicCallMeta),
				"call_id", evt.CallID,
				"reason", err,
			)
		}
		return
	}
	if b.logger != nil {
		b.logger.Info("📵 incoming call blocked",
			"from", callFrom.String(),
			"to", callLogTo(b, evt.BasicCallMeta),
			"call_id", evt.CallID,
		)
	}
	replyText := strings.TrimSpace(cfg.AntiCallMessage)
	if replyText == "" || !evt.GroupJID.IsEmpty() {
		return
	}
	callerKey := callFrom.ToNonAD().String()
	if !b.shouldSendCallReply(callerKey) {
		return
	}
	_, _, _, _ = b.sender.Send(callCtx, callFrom.ToNonAD(), &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(replyText),
		},
	})
}

func (b *Bot) resolvePrivacyMention(ctx context.Context, destJID types.JID, rawSenderJID, senderAlt string) (string, string) {
	rawSenderJID = strings.TrimSpace(rawSenderJID)
	senderAlt = strings.TrimSpace(senderAlt)
	rawUser := stripJIDUser(rawSenderJID)
	altUser := stripJIDUser(senderAlt)

	if destJID.Server == types.GroupServer && b != nil && b.groups != nil {
		if info, err := b.groups.GetInfo(ctx, destJID.ToNonAD().String()); err == nil {
			for _, p := range info.Participants {
				pJIDUser := stripJIDUser(p.JID)
				pLIDUser := stripJIDUser(p.LID)
				pPNUser := stripJIDUser(p.PhoneNumber)
				matchesRaw := rawUser != "" && (pJIDUser == rawUser || pLIDUser == rawUser || pPNUser == rawUser)
				matchesAlt := altUser != "" && (pJIDUser == altUser || pLIDUser == altUser || pPNUser == altUser)
				if (matchesRaw || matchesAlt) && strings.TrimSpace(p.JID) != "" {
					if parsed, perr := types.ParseJID(strings.TrimSpace(p.JID)); perr == nil && !parsed.IsEmpty() {
						nonAD := parsed.ToNonAD()
						return nonAD.String(), nonAD.User
					}
					return p.JID, pJIDUser
				}
			}
		}
	}

	if parsed, err := types.ParseJID(rawSenderJID); err == nil && !parsed.IsEmpty() {
		nonAD := parsed.ToNonAD()
		if nonAD.Server == types.HiddenUserServer {
			if alt, aerr := types.ParseJID(senderAlt); aerr == nil && !alt.IsEmpty() && alt.ToNonAD().Server == types.DefaultUserServer {
				nonAD = alt.ToNonAD()
			} else if b != nil && b.client != nil && b.client.Store != nil && b.client.Store.LIDs != nil {
				if pn, lerr := b.client.Store.LIDs.GetPNForLID(ctx, nonAD); lerr == nil && !pn.IsEmpty() {
					nonAD = pn.ToNonAD()
				}
			}
		}
		return nonAD.String(), nonAD.User
	}
	return rawSenderJID, rawUser
}

func (b *Bot) forwardViewOnceMedia(ctx context.Context, evt *events.Message, target, caption string, att command.Attachment) {
	destJID, ok := b.resolvePrivacyTargetJID(target, evt.Info.Chat.ToNonAD().String())
	if !ok || b.client == nil {
		return
	}
	senderAlt, _ := resolveAltJIDs(b.client, evt)
	rawSender := evt.Info.Sender.ToNonAD().String()
	mentionJID, mentionUser := b.resolvePrivacyMention(ctx, destJID, rawSender, senderAlt)
	if mentionUser == "" {
		mentionUser = stripJIDUser(rawSender)
	}
	header := fmt.Sprintf("👁️ *Auto-View-Once Captured*\nFrom: @%s", mentionUser)
	if evt.Info.IsGroup {
		chatTitle := evt.Info.Chat.ToNonAD().String()
		if b.groups != nil {
			if info, err := b.groups.GetInfo(ctx, chatTitle); err == nil && strings.TrimSpace(info.Name) != "" {
				chatTitle = info.Name
			}
		}
		header += fmt.Sprintf("\nGroup: *%s*", chatTitle)
	}
	if caption != "" {
		header += "\nCaption: " + caption
	}
	var mentions []string
	if mentionJID != "" {
		mentions = []string{mentionJID}
	}
	b.sendRecoveredMedia(ctx, destJID, header, mentions, att, false)
}

func (b *Bot) sendRecoveredMedia(ctx context.Context, destJID types.JID, header string, mentions []string, att command.Attachment, stickerAnimated bool) {
	var msg *waE2E.Message
	var err error
	switch att.Kind {
	case command.MediaImage:
		msg, err = b.encodeImageReply(ctx, command.ImageReply{
			Data:     att.Data,
			MIMEType: att.MIMEType,
			Caption:  header,
			Mentions: mentions,
		}, nil)
	case command.MediaVideo:
		msg, err = b.encodeVideoReply(ctx, command.VideoReply{
			Data:     att.Data,
			Caption:  header,
			Mentions: mentions,
		}, nil)
	case command.MediaAudio:
		_, _, _, _ = b.sender.Send(ctx, destJID, &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(header),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		})
		msg, err = b.encodeAudioReply(ctx, command.AudioReply{
			Data:     att.Data,
			MIMEType: att.MIMEType,
		}, nil)
	case command.MediaSticker:
		_, _, _, _ = b.sender.Send(ctx, destJID, &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(header),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		})
		msg, err = b.encodeSticker(ctx, command.Sticker{
			Data:     att.Data,
			MIMEType: att.MIMEType,
			Animated: stickerAnimated,
		}, nil)
	default:
		msg = &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String(header),
				ContextInfo: &waE2E.ContextInfo{MentionedJID: mentions},
			},
		}
	}
	if err != nil || msg == nil {
		if b.logger != nil && err != nil {
			b.logger.Warn("encode recovered privacy media", "dest", destJID.String(), "kind", att.Kind, "error", err)
		}
		return
	}
	if _, _, _, sendErr := b.sender.Send(ctx, destJID, msg); sendErr != nil && b.logger != nil {
		b.logger.Warn("send recovered privacy media", "dest", destJID.String(), "kind", att.Kind, "error", sendErr)
	}
}

func (b *Bot) resolvePrivacyTargetJID(target, originChat string) (types.JID, bool) {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "", "off":
		return types.EmptyJID, false
	case "chat":
		j, err := types.ParseJID(originChat)
		return j, err == nil && !j.IsEmpty()
	case "owner":
		owners := owner.List()
		if len(owners) > 0 {
			if j, err := types.ParseJID(owners[0] + "@s.whatsapp.net"); err == nil && !j.IsEmpty() {
				return j, true
			}
		}
		if b.client != nil && b.client.Store != nil && b.client.Store.ID != nil {
			return b.client.Store.ID.ToNonAD(), true
		}
		return types.EmptyJID, false
	default:
		j, err := types.ParseJID(target)
		return j, err == nil && !j.IsEmpty()
	}
}
