package whatsapp

import (
	"context"
	"encoding/hex"
	"fmt"
	"google.golang.org/protobuf/proto"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/dispatcher"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

// processJob wraps processMessage with durable queue accounting when a message
// queue is configured. Live messages are pre-claimed atomically on enqueue via
// EnqueueAndClaim so duplicate deliveries are dropped without a second DB claim.
func (b *Bot) processJob(ctx context.Context, evt *events.Message) error {
	if evt == nil || evt.Message == nil {
		return nil
	}
	var err error
	if b.jobProc == nil {
		err = b.processMessage(ctx, evt)
	} else {
		err = b.jobProc.ProcessPreClaimed(ctx, evt, 1)
	}
	if err != nil && b.logger != nil {
		b.logger.Error("❌ message processing failed",
			"from", evt.Info.Sender.ToNonAD().String(),
			"to", evt.Info.Chat.ToNonAD().String(),
			"message_id", string(evt.Info.ID),
			"reason", err,
		)
	}
	return err
}

func (b *Bot) rememberSoundSticker(ctx context.Context, chatJID, messageID string, msg *waE2E.Message) {
	if b.audioCache == nil || msg == nil {
		return
	}
	b.audioCache.Remember(ctx, b.moderation, chatJID, messageID, msg)
}

var quotedAudioCommands = map[string]struct{}{
	"steal":        {},
	"take":         {},
	"rebrand":      {},
	"extract":      {},
	"toaudio":      {},
	"mp3":          {},
	"tovideo":      {},
	"mp4":          {},
	"dub":          {},
	"audiosticker": {},
	"stdio":        {},
	"sticker":      {},
	"s":            {},
	"sreact":       {},
	"sr":           {},
	"bansticker":   {},
	"blsticker":    {},
	"blocksticker": {},
	"unbansticker": {},
	"unblsticker":  {},
	"allowsticker": {},
	"mix":          {},
	"merge":        {},
	"voice":        {},
	"sound":        {},
	"tape":         {},
	"deck":         {},
	"tapedeck":     {},
	"cassette":     {},
}

func maybeNeedsQuotedStickerAudio(text string) bool {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if _, ok := quotedAudioCommands[strings.ToLower(first)]; ok {
		return true
	}
	r, _ := utf8.DecodeRuneInString(first)
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return false
	}
	cmdWord := strings.TrimFunc(strings.ToLower(first), func(ch rune) bool {
		return !unicode.IsLetter(ch) && !unicode.IsDigit(ch)
	})
	_, ok := quotedAudioCommands[cmdWord]
	return ok
}

func (b *Bot) hydrateQuotedSoundSticker(ctx context.Context, msg *command.Message) {
	if b.audioCache == nil || msg == nil || msg.StickerAudioSource != nil {
		return
	}
	if msg.QuotedMessageID == "" && msg.QuotedSticker == nil {
		return
	}
	var quotedSHA string
	if msg.QuotedSticker != nil {
		quotedSHA = msg.QuotedSticker.FileSHA256
	}
	cachedAudio := b.audioCache.LookupMemory(msg.Chat, msg.QuotedMessageID, quotedSHA)
	if cachedAudio == nil && (msg.QuotedSticker != nil || maybeNeedsQuotedStickerAudio(msg.Text)) {
		cachedAudio = b.audioCache.Lookup(ctx, b.moderation, msg.Chat, msg.QuotedMessageID, quotedSHA)
	}
	if cachedAudio == nil {
		return
	}
	src := newAudioMediaSource(b.client, cachedAudio)
	if src == nil {
		return
	}
	msg.StickerAudioSource = src
	if msg.QuotedSticker != nil {
		msg.QuotedSticker.IsAudioSticker = true
		if msg.QuotedSticker.AudioSHA256 == "" && len(cachedAudio.GetFileSHA256()) > 0 {
			msg.QuotedSticker.AudioSHA256 = hex.EncodeToString(cachedAudio.GetFileSHA256())
		}
	}
}

func (b *Bot) processMessage(ctx context.Context, evt *events.Message) error {
	start := time.Now()
	b.rememberSoundSticker(ctx, evt.Info.Chat.String(), string(evt.Info.ID), evt.Message)

	message, ok := DecodeMessage(b.client, evt)
	if !ok {
		return nil
	}
	if unwrapped := unwrapMessage(evt.Message, 0); unwrapped != nil && unwrapped.GetPollUpdateMessage() != nil {
		voteEvt := evt
		if unwrapped != evt.Message {
			copied := *evt
			copied.Message = unwrapped
			voteEvt = &copied
		}
		pollVote, err := b.client.DecryptPollVote(ctx, voteEvt)
		if err != nil {
			if b.logger != nil {
				b.logger.Debug("decrypt poll vote failed", "chat", evt.Info.Chat.String(), "message_id", string(evt.Info.ID), "error", err)
			}
			return nil
		}
		selected := pollVote.GetSelectedOptions()
		if len(selected) == 0 {
			return nil
		}
		pollID := unwrapped.GetPollUpdateMessage().GetPollCreationMessageKey().GetID()
		if pollID == "" {
			return nil
		}
		message.PollVote = &command.PollVote{
			PollMessageID:  pollID,
			SelectedHashes: selected,
		}
	}
	message.SupportsMessageEdits = true
	message.ModerationStore = b.moderation
	message.AccountService = b.accountSvc
	message.WelcomeService = b.welcomeService
	message.ProfileLookup = b.welcomeService
	if b.groups != nil {
		message.GroupService = b.groups
		if message.Group && message.SenderAlt == "" && strings.HasSuffix(strings.ToLower(message.Sender), "@lid") {
			if info, err := b.groups.GetInfo(ctx, message.Chat); err == nil {
				senderUser := stripJIDUser(message.Sender)
				for _, p := range info.Participants {
					if stripJIDUser(p.LID) == senderUser || stripJIDUser(p.JID) == senderUser {
						if p.PhoneNumber != "" {
							message.SenderAlt = p.PhoneNumber
							break
						}
						if p.JID != "" && !strings.HasSuffix(strings.ToLower(p.JID), "@lid") {
							message.SenderAlt = p.JID
							break
						}
					}
				}
			}
		}
	}
	b.hydrateQuotedSoundSticker(ctx, &message)
	b.hydrateQuotedViewOnce(ctx, &message)

	reply := func(ctx context.Context, response command.Reply) error {
		if response.Album != nil && len(response.Album.Items) > 0 {
			return b.sendAlbumReply(ctx, evt.Info.Chat, *response.Album, evt)
		}
		if response.RichHTML != nil {
			return b.sendRichHTMLReply(ctx, evt.Info.Chat, *response.RichHTML)
		}
		var outgoing *waE2E.Message
		var err error
		switch {
		case response.Status != nil:
			status := response.Status.Text
			outgoing = EncodeQuotedReply(evt, status)
			if response.Status.ID != "" {
				outgoing = b.client.BuildEdit(evt.Info.Chat, types.MessageID(response.Status.ID), &waE2E.Message{Conversation: proto.String(status)})
			}
		case response.Reaction != "":
			sender := evt.Info.Sender
			if evt.Info.IsFromMe {
				sender = types.EmptyJID
			}
			outgoing = b.client.BuildReaction(evt.Info.Chat, sender, evt.Info.ID, response.Reaction)
		case response.RevokeMessageID != "":
			privacy.Default().Cache().MarkBotRevoked(evt.Info.Chat.ToNonAD().String(), response.RevokeMessageID)
			outgoing = b.client.BuildRevoke(evt.Info.Chat, types.EmptyJID, types.MessageID(response.RevokeMessageID))
		case response.Poll != nil:
			outgoing = b.client.BuildPollCreation(response.Poll.Name, response.Poll.Options, response.Poll.SelectableCount)
		case response.StickerReaction != nil:
			outgoing, err = b.encodeStickerReaction(ctx, *response.StickerReaction, evt.Info.Chat)
		case response.Video != nil:
			outgoing, err = b.encodeVideoReply(ctx, *response.Video, evt)
		case response.VideoNote != nil:
			outgoing, err = b.encodeVideoNoteReply(ctx, *response.VideoNote, evt)
		case response.Document != nil:
			outgoing, err = b.encodeDocumentReply(ctx, *response.Document, evt)
		case response.Image != nil && response.Image.HelpMenuBody != "":
			media := *response.Image
			media.Caption = ""
			outgoing, err = b.encodeImageReply(ctx, media, evt)
			if err == nil {
				outgoing, err = buildHelpMenu(media.HelpMenuBody, outgoing.ImageMessage)
			}
		case response.Image != nil:
			outgoing, err = b.encodeImageReply(ctx, *response.Image, evt)
		case response.Audio != nil:
			outgoing, err = b.encodeAudioReply(ctx, *response.Audio, evt)
		case response.Sticker != nil:
			outgoing, err = b.encodeSticker(ctx, *response.Sticker, evt)
		default:
			if response.Text == "" {
				return fmt.Errorf("reply must contain text or media")
			}
			outgoing = EncodeQuotedReply(evt, response.Text, response.Mentions...)
		}
		if err != nil {
			return err
		}

		sendStart := time.Now()
		resp, sent, state, err := b.sender.Send(ctx, evt.Info.Chat, outgoing)
		sendElapsed := time.Since(sendStart)
		totalElapsed := time.Since(start)
		if err != nil {
			if state == dispatcher.StateUnknown {
				return fmt.Errorf("send reply (unknown outcome, not retried): %w", err)
			}
			return fmt.Errorf("send reply: %w", err)
		}
		if b.logger != nil {
			attrs := []any{
				"chat", evt.Info.Chat.String(),
				"message_id", string(evt.Info.ID),
				"state", string(state),
				"total_ms", totalElapsed.Milliseconds(),
				"send_ms", sendElapsed.Milliseconds(),
				"wa_queue_ms", resp.DebugTimings.Queue.Milliseconds(),
				"wa_get_devices_ms", resp.DebugTimings.GetDevices.Milliseconds(),
				"wa_group_encrypt_ms", resp.DebugTimings.GroupEncrypt.Milliseconds(),
				"wa_peer_encrypt_ms", resp.DebugTimings.PeerEncrypt.Milliseconds(),
				"wa_send_ms", resp.DebugTimings.Send.Milliseconds(),
				"wa_resp_ms", resp.DebugTimings.Resp.Milliseconds(),
				"wa_retry_ms", resp.DebugTimings.Retry.Milliseconds(),
			}
			if totalElapsed >= 500*time.Millisecond {
				b.logger.Info("slow WhatsApp reply timing", attrs...)
			} else {
				b.logger.Debug("WhatsApp reply timing", attrs...)
			}
		}
		if response.OnTextSent != nil && response.Text != "" && resp != nil {
			if err := response.OnTextSent(string(resp.ID)); err != nil {
				slog.Warn("could not bind quiz prompt", "error", err)
			}
		}
		if response.Status != nil && response.Status.OnSent != nil && resp != nil {
			response.Status.OnSent(string(resp.ID))
		}
		if response.Poll != nil && response.Poll.OnSent != nil && resp != nil {
			response.Poll.OnSent(string(resp.ID))
		}
		b.rememberSoundSticker(ctx, evt.Info.Chat.String(), string(resp.ID), sent)
		return nil
	}
	return b.processor.Handle(ctx, message, reply)
}
