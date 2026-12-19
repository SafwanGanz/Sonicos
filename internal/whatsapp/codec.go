package whatsapp

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func ShouldIgnoreMessage(evt *events.Message) bool {
	return evt == nil ||
		evt.Info.Chat == types.StatusBroadcastJID ||
		evt.Info.Chat.IsBroadcastList() ||
		evt.SourceWebMsg != nil ||
		evt.UnavailableRequestID != ""
}

// isNonActionableProtocolEvent reports whether evt carries only transport or
// encryption metadata (such as a SenderKeyDistributionMessage sibling or a
// non-user ProtocolMessage) without user-visible content. Because WhatsApp
// delivers <enc type="pkmsg"> (SKDM) and <enc type="skmsg"> (command) under
// the same message ID, non-actionable siblings must not claim the durable
// queue or idempotency slot before the real message arrives.
func isNonActionableProtocolEvent(evt *events.Message) bool {
	if evt == nil || evt.Message == nil {
		return true
	}
	if isViewOnceEvent(evt) || evt.Info.IsGroupStatus || hasGroupStatusWrapper(evt.Message) {
		return false
	}
	if extractText(evt.Message) != "" || extractStickerInfo(evt.Message) != nil {
		return false
	}
	m := unwrapMessage(evt.Message, 0)
	if m == nil {
		return true
	}
	if helpIndexSelected(m) ||
		m.GetPollUpdateMessage() != nil ||
		m.GetPollCreationMessage() != nil ||
		m.GetPollCreationMessageV2() != nil ||
		m.GetPollCreationMessageV3() != nil ||
		m.GetImageMessage() != nil ||
		m.GetVideoMessage() != nil ||
		m.GetAudioMessage() != nil ||
		m.GetDocumentMessage() != nil ||
		m.GetPtvMessage() != nil ||
		m.GetStickerMessage() != nil ||
		m.GetAudioStickerMessage() != nil ||
		m.GetContactMessage() != nil ||
		m.GetContactsArrayMessage() != nil ||
		m.GetLocationMessage() != nil ||
		m.GetLiveLocationMessage() != nil ||
		m.GetReactionMessage() != nil ||
		m.GetEncReactionMessage() != nil ||
		m.GetButtonsResponseMessage() != nil ||
		m.GetListResponseMessage() != nil ||
		m.GetTemplateButtonReplyMessage() != nil ||
		m.GetInteractiveResponseMessage() != nil {
		return false
	}
	return true
}

func DecodeMessage(client *whatsmeow.Client, evt *events.Message) (command.Message, bool) {
	if ShouldIgnoreMessage(evt) || isNonActionableProtocolEvent(evt) {
		return command.Message{}, false
	}
	text := extractText(evt.Message)
	incoming := unwrapMessage(evt.Message, 0)
	if helpIndexSelected(incoming) || matchesHelpButton("", incoming.GetConversation()) || matchesHelpButton("", incoming.GetExtendedTextMessage().GetText()) {
		text = command.CurrentPrefix() + "help index"
	}
	stickerInfo := extractStickerInfo(evt.Message)
	ctxInfo := messageContextInfo(evt.Message)
	isViewOnce := isViewOnceEvent(evt)
	mediaSource := newMediaSource(client, evt.Message)
	if isViewOnce {
		if direct := newDownloadableDirectMediaSource(client, evt.Message); direct != nil {
			mediaSource = direct
		} else {
			mediaSource = newQuotedMediaSource(client, evt.Message)
		}
	}
	_, quotedKind, _ := findMedia(quotedMessage(evt.Message))
	quotedMedia := newQuotedMediaSource(client, evt.Message)
	isGroupStatus := evt.Info.IsGroupStatus || hasGroupStatusWrapper(evt.Message)
	hasPollUpdate := unwrapMessage(evt.Message, 0).GetPollUpdateMessage() != nil
	if text == "" && stickerInfo == nil && !evt.Info.IsGroup && mediaSource == nil && !hasPollUpdate {
		return command.Message{}, false
	}
	var mentioned []string
	var quotedSender, quotedID string
	if ctxInfo != nil {
		mentioned = append([]string(nil), ctxInfo.GetMentionedJID()...)
		quotedSender = ctxInfo.GetParticipant()
		quotedID = ctxInfo.GetStanzaID()
	}
	var quotedFromMe bool
	if client != nil && client.Store != nil && client.Store.ID != nil && quotedSender != "" {
		quotedFromMe = stripJIDUser(quotedSender) == client.Store.ID.User
	}
	botMentioned := isBotMentioned(client, mentioned)
	senderAlt, chatAlt := resolveAltJIDs(client, evt)
	return command.Message{
		ID:                 string(evt.Info.ID),
		Chat:               evt.Info.Chat.ToNonAD().String(),
		ChatAlt:            chatAlt,
		Sender:             evt.Info.Sender.ToNonAD().String(),
		SenderAlt:          senderAlt,
		SenderName:         strings.TrimSpace(evt.Info.PushName),
		FromMe:             evt.Info.IsFromMe,
		Text:               text,
		Group:              evt.Info.IsGroup,
		Timestamp:          evt.Info.Timestamp,
		MentionedJIDs:      mentioned,
		QuotedSender:       quotedSender,
		QuotedMessageID:    quotedID,
		QuotedFromMe:       quotedFromMe,
		QuotedText:         extractText(quotedMessage(evt.Message)),
		Sticker:            stickerInfo,
		QuotedSticker:      extractStickerInfo(quotedMessage(evt.Message)),
		IsViewOnce:         isViewOnce,
		QuotedViewOnce:     hasViewOnceWrapper(quotedMessage(evt.Message)),
		IsGroupStatus:      isGroupStatus,
		BotMentioned:       botMentioned,
		MediaSource:        mediaSource,
		QuotedMedia:        quotedMedia,
		QuotedMediaKind:    quotedKind,
		StickerAudioSource: newStickerAudioSource(client, evt.Message),
		GroupService:       newGroupService(client),
	}, true
}

func isBotMentioned(client *whatsmeow.Client, mentioned []string) bool {
	if len(mentioned) == 0 || client == nil || client.Store == nil {
		return false
	}
	var selfUsers []string
	if client.Store.ID != nil && client.Store.ID.User != "" {
		selfUsers = append(selfUsers, stripJIDUser(client.Store.ID.User))
	}
	if !client.Store.LID.IsEmpty() && client.Store.LID.User != "" {
		selfUsers = append(selfUsers, stripJIDUser(client.Store.LID.User))
	}
	if len(selfUsers) == 0 {
		return false
	}
	for _, m := range mentioned {
		mu := stripJIDUser(m)
		for _, su := range selfUsers {
			if mu == su {
				return true
			}
		}
	}
	return false
}

func isViewOnceEvent(evt *events.Message) bool {
	return evt != nil && (evt.IsViewOnce || hasViewOnceWrapper(evt.Message) || hasViewOnceWrapper(evt.RawMessage))
}

func hasViewOnceWrapper(message *waE2E.Message) bool {
	return hasViewOnceWrapperDepth(message, 0)
}

func hasViewOnceWrapperDepth(message *waE2E.Message, depth int) bool {
	if message == nil || depth > 6 {
		return false
	}
	if message.GetViewOnceMessage() != nil ||
		message.GetViewOnceMessageV2() != nil ||
		message.GetViewOnceMessageV2Extension() != nil {
		return true
	}
	if message.GetImageMessage().GetViewOnce() ||
		message.GetVideoMessage().GetViewOnce() ||
		message.GetAudioMessage().GetViewOnce() ||
		message.GetExtendedTextMessage().GetViewOnce() {
		return true
	}
	for _, inner := range []*waE2E.Message{
		message.GetEphemeralMessage().GetMessage(),
		message.GetDeviceSentMessage().GetMessage(),
		message.GetDocumentWithCaptionMessage().GetMessage(),
		message.GetBotInvokeMessage().GetMessage(),
		message.GetAssociatedChildMessage().GetMessage(),
		message.GetGroupStatusMessageV2().GetMessage(),
		message.GetEditedMessage().GetMessage(),
	} {
		if inner != nil && hasViewOnceWrapperDepth(inner, depth+1) {
			return true
		}
	}
	return false
}

func hasGroupStatusWrapper(message *waE2E.Message) bool {
	return hasGroupStatusWrapperDepth(message, 0)
}

func hasGroupStatusWrapperDepth(message *waE2E.Message, depth int) bool {
	if message == nil || depth > 6 {
		return false
	}
	if message.GetGroupStatusMessage() != nil ||
		message.GetGroupStatusMessageV2() != nil ||
		message.GetGroupStatusMentionMessage() != nil {
		return true
	}
	if p := message.GetProtocolMessage(); p != nil && p.GetType() == waE2E.ProtocolMessage_STATUS_MENTION_MESSAGE {
		return true
	}
	for _, inner := range []*waE2E.Message{
		message.GetEphemeralMessage().GetMessage(),
		message.GetViewOnceMessage().GetMessage(),
		message.GetViewOnceMessageV2().GetMessage(),
		message.GetDeviceSentMessage().GetMessage(),
	} {
		if inner != nil && hasGroupStatusWrapperDepth(inner, depth+1) {
			return true
		}
	}
	return false
}

func stripJIDUser(jid string) string {
	jid = strings.TrimSpace(jid)
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	return jid
}

func resolveAltJIDs(client *whatsmeow.Client, evt *events.Message) (senderAlt string, chatAlt string) {
	if evt == nil {
		return "", ""
	}
	return resolveAltJIDsFromInfo(client, evt.Info)
}

func resolveAltJIDsFromInfo(client *whatsmeow.Client, info types.MessageInfo) (senderAlt string, chatAlt string) {
	lookupPN := func(jid types.JID) string {
		if jid.Server != types.HiddenUserServer || client == nil || client.Store == nil || client.Store.LIDs == nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if pn, err := client.Store.LIDs.GetPNForLID(ctx, jid.ToNonAD()); err == nil && !pn.IsEmpty() {
			return pn.ToNonAD().String()
		}
		return ""
	}

	if !info.SenderAlt.IsEmpty() {
		senderAlt = info.SenderAlt.ToNonAD().String()
	} else {
		senderAlt = lookupPN(info.Sender)
	}

	if !info.IsGroup {
		switch {
		case info.IsFromMe && !info.RecipientAlt.IsEmpty():
			chatAlt = info.RecipientAlt.ToNonAD().String()
		case !info.IsFromMe && !info.SenderAlt.IsEmpty():
			chatAlt = info.SenderAlt.ToNonAD().String()
		default:
			chatAlt = lookupPN(info.Chat)
		}
	}
	return senderAlt, chatAlt
}

func EncodeQuotedReply(evt *events.Message, text string, mentions ...string) *waE2E.Message {
	ctxInfo := quotedContext(evt)
	if ctxInfo == nil && len(mentions) == 0 {
		return &waE2E.Message{
			Conversation: proto.String(text),
		}
	}
	if ctxInfo == nil {
		ctxInfo = &waE2E.ContextInfo{}
	}
	if len(mentions) > 0 {
		ctxInfo.MentionedJID = mentions
	}
	return &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String(text),
			ContextInfo: ctxInfo,
		},
	}
}

func quotedMessage(message *waE2E.Message) *waE2E.Message {
	if info := messageContextInfo(message); info != nil {
		return info.GetQuotedMessage()
	}
	return nil
}

func messageContextInfo(message *waE2E.Message) *waE2E.ContextInfo {
	message = unwrapMessage(message, 0)
	if message == nil {
		return nil
	}
	for _, info := range []*waE2E.ContextInfo{
		message.GetInteractiveResponseMessage().GetContextInfo(),
		message.GetButtonsResponseMessage().GetContextInfo(),
		message.GetTemplateButtonReplyMessage().GetContextInfo(),
		message.GetExtendedTextMessage().GetContextInfo(),
		message.GetImageMessage().GetContextInfo(),
		message.GetVideoMessage().GetContextInfo(),
		message.GetPtvMessage().GetContextInfo(),
		message.GetAudioMessage().GetContextInfo(),
		message.GetDocumentMessage().GetContextInfo(),
	} {
		if info != nil {
			return info
		}
	}
	return nil
}

func extractText(message *waE2E.Message) string {
	message = unwrapMessage(message, 0)
	if message == nil {
		return ""
	}
	for _, text := range []string{
		message.GetConversation(),
		message.GetExtendedTextMessage().GetText(),
		message.GetImageMessage().GetCaption(),
		message.GetVideoMessage().GetCaption(),
		message.GetPtvMessage().GetCaption(),
		message.GetDocumentMessage().GetCaption(),
	} {
		if text = strings.TrimSpace(text); text != "" {
			return text
		}
	}
	return ""
}

func extractStickerInfo(message *waE2E.Message) *command.StickerInfo {
	st, viaAudioWrapper := unwrapStickerMessage(message, false, 0)
	if st == nil {
		return nil
	}
	fileSHA := hex.EncodeToString(st.GetFileSHA256())
	var audioSHA string
	hasAudio := viaAudioWrapper
	if au := st.GetAudioMessage(); au != nil {
		hasAudio = true
		audioSHA = hex.EncodeToString(au.GetFileSHA256())
	}
	if fileSHA == "" && audioSHA == "" {
		return nil
	}
	return &command.StickerInfo{
		FileSHA256:     fileSHA,
		AudioSHA256:    audioSHA,
		IsAudioSticker: hasAudio,
		IsAnimated:     st.GetIsAnimated(),
	}
}

func unwrapStickerMessage(message *waE2E.Message, viaAudioWrapper bool, depth int) (*waE2E.StickerMessage, bool) {
	if message == nil || depth > 6 {
		return nil, false
	}
	if st := message.GetStickerMessage(); st != nil {
		return st, viaAudioWrapper
	}
	if inner := message.GetAudioStickerMessage().GetMessage(); inner != nil {
		if st, hasAudio := unwrapStickerMessage(inner, true, depth+1); st != nil {
			return st, hasAudio
		}
	}
	for _, inner := range []*waE2E.Message{
		message.GetEphemeralMessage().GetMessage(),
		message.GetViewOnceMessage().GetMessage(),
		message.GetViewOnceMessageV2().GetMessage(),
		message.GetViewOnceMessageV2Extension().GetMessage(),
		message.GetLottieStickerMessage().GetMessage(),
		message.GetDeviceSentMessage().GetMessage(),
	} {
		if inner != nil {
			if st, hasAudio := unwrapStickerMessage(inner, viaAudioWrapper, depth+1); st != nil {
				return st, hasAudio
			}
		}
	}
	return nil, false
}

func StripQuotedContext(msg *waE2E.Message) *waE2E.Message {
	if msg == nil {
		return nil
	}

	cloned := proto.Clone(msg).(*waE2E.Message)

	for _, target := range []*waE2E.ContextInfo{
		cloned.GetInteractiveMessage().GetContextInfo(),
		cloned.GetExtendedTextMessage().GetContextInfo(),
		cloned.GetImageMessage().GetContextInfo(),
		cloned.GetVideoMessage().GetContextInfo(),
		cloned.GetPtvMessage().GetContextInfo(),
		cloned.GetAudioMessage().GetContextInfo(),
		cloned.GetDocumentMessage().GetContextInfo(),
		cloned.GetStickerMessage().GetContextInfo(),
	} {
		if target != nil {
			target.QuotedMessage = nil
		}
	}

	if cloned.GetAudioStickerMessage() != nil && cloned.GetAudioStickerMessage().GetMessage() != nil {
		if stickerMsg := cloned.GetAudioStickerMessage().GetMessage().GetStickerMessage(); stickerMsg != nil {
			if ctx := stickerMsg.GetContextInfo(); ctx != nil {
				ctx.QuotedMessage = nil
			}
		}
	}

	return cloned
}
