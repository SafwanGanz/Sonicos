package whatsapp

import (
	"testing"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/polymorfa/hypermeow/proto/waCommon"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestDecodeMessageAcceptsDMPollUpdate(t *testing.T) {
	evt := &events.Message{
		Message: &waE2E.Message{
			PollUpdateMessage: &waE2E.PollUpdateMessage{
				PollCreationMessageKey: &waCommon.MessageKey{
					ID: proto.String("poll-123"),
				},
			},
		},
	}
	evt.Info.ID = "vote-1"
	evt.Info.Chat = types.NewJID("12345", types.DefaultUserServer)
	evt.Info.Sender = types.NewJID("12345", types.DefaultUserServer)
	evt.Info.IsGroup = false

	msg, ok := DecodeMessage(nil, evt)
	if !ok {
		t.Fatal("expected DecodeMessage to accept DM PollUpdateMessage")
	}
	if msg.ID != "vote-1" {
		t.Fatalf("expected message ID vote-1, got %q", msg.ID)
	}
}

func TestQuotedContextAndEncodeQuotedReplyForPollVote(t *testing.T) {
	evt := &events.Message{
		Message: &waE2E.Message{
			PollUpdateMessage: &waE2E.PollUpdateMessage{
				PollCreationMessageKey: &waCommon.MessageKey{
					ID: proto.String("poll-123"),
				},
			},
		},
	}
	evt.Info.ID = "vote-1"
	evt.Info.Chat = types.NewJID("12345", types.DefaultUserServer)
	evt.Info.Sender = types.NewJID("12345", types.DefaultUserServer)

	if ctxInfo := quotedContext(evt); ctxInfo != nil {
		t.Fatalf("expected nil quotedContext for PollUpdateMessage, got %+v", ctxInfo)
	}

	out := EncodeQuotedReply(evt, "Download failed")
	if out.GetConversation() != "Download failed" {
		t.Fatalf("expected Conversation text, got %+v", out)
	}

	outMention := EncodeQuotedReply(evt, "Done", "12345@s.whatsapp.net")
	if outMention.GetExtendedTextMessage().GetText() != "Done" {
		t.Fatalf("expected ExtendedTextMessage text Done, got %+v", outMention)
	}
	if len(outMention.GetExtendedTextMessage().GetContextInfo().GetMentionedJID()) != 1 {
		t.Fatalf("expected 1 mentioned JID, got %+v", outMention.GetExtendedTextMessage().GetContextInfo())
	}
}

func TestFindMediaDocumentOctetStreamByExtension(t *testing.T) {
	cases := []struct {
		name     string
		mime     string
		fileName string
		wantKind command.MediaKind
		wantMIME string
	}{
		{
			name:     "mp4 octet-stream",
			mime:     "application/octet-stream",
			fileName: "clip.mp4",
			wantKind: command.MediaVideo,
			wantMIME: "video/mp4",
		},
		{
			name:     "m4a octet-stream",
			mime:     "application/octet-stream",
			fileName: "voice.m4a",
			wantKind: command.MediaAudio,
			wantMIME: "audio/mp4",
		},
		{
			name:     "non-media document",
			mime:     "application/octet-stream",
			fileName: "notes.pdf",
			wantKind: "",
			wantMIME: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := &waE2E.Message{
				DocumentMessage: &waE2E.DocumentMessage{
					Mimetype: proto.String(tc.mime),
					FileName: proto.String(tc.fileName),
				},
			}
			dl, kind, mime := findMedia(msg)
			if tc.wantKind == "" {
				if dl != nil || kind != "" || mime != "" {
					t.Fatalf("expected non-media document to return empty, got dl=%v kind=%q mime=%q", dl, kind, mime)
				}
				return
			}
			if dl == nil || kind != tc.wantKind || mime != tc.wantMIME {
				t.Fatalf("got (%v, %q, %q), want (non-nil, %q, %q)", dl, kind, mime, tc.wantKind, tc.wantMIME)
			}
		})
	}
}

func TestDecodeMessageExtractsSenderAndChatAltJIDs(t *testing.T) {
	// Incoming DM addressed via LID with SenderAlt phone JID.
	dmEvt := &events.Message{
		Message: &waE2E.Message{Conversation: proto.String("!ping")},
	}
	dmEvt.Info.ID = "dm-1"
	dmEvt.Info.Chat = types.NewJID("99887766", types.HiddenUserServer)
	dmEvt.Info.Sender = types.NewJID("99887766", types.HiddenUserServer)
	dmEvt.Info.SenderAlt = types.NewJID("15551234567", types.DefaultUserServer)
	dmEvt.Info.IsGroup = false
	dmEvt.Info.IsFromMe = false

	dmMsg, ok := DecodeMessage(nil, dmEvt)
	if !ok {
		t.Fatal("expected DecodeMessage to accept DM")
	}
	if dmMsg.SenderAlt != "15551234567@s.whatsapp.net" || dmMsg.ChatAlt != "15551234567@s.whatsapp.net" {
		t.Fatalf("unexpected DM alt JIDs: senderAlt=%q chatAlt=%q", dmMsg.SenderAlt, dmMsg.ChatAlt)
	}

	// Outgoing FromMe DM addressed via LID with RecipientAlt phone JID.
	selfDMEvt := &events.Message{
		Message: &waE2E.Message{Conversation: proto.String("!bot off")},
	}
	selfDMEvt.Info.ID = "dm-2"
	selfDMEvt.Info.Chat = types.NewJID("99887766", types.HiddenUserServer)
	selfDMEvt.Info.Sender = types.NewJID("15550000001", types.DefaultUserServer)
	selfDMEvt.Info.RecipientAlt = types.NewJID("15551234567", types.DefaultUserServer)
	selfDMEvt.Info.IsGroup = false
	selfDMEvt.Info.IsFromMe = true

	selfDMMsg, ok := DecodeMessage(nil, selfDMEvt)
	if !ok {
		t.Fatal("expected DecodeMessage to accept FromMe DM")
	}
	if selfDMMsg.ChatAlt != "15551234567@s.whatsapp.net" {
		t.Fatalf("expected ChatAlt from RecipientAlt, got %q", selfDMMsg.ChatAlt)
	}

	// Group message with LID sender and SenderAlt PN (ChatAlt must stay empty for groups).
	grpEvt := &events.Message{
		Message: &waE2E.Message{Conversation: proto.String("!help")},
	}
	grpEvt.Info.ID = "grp-1"
	grpEvt.Info.Chat = types.NewJID("1203630001", types.GroupServer)
	grpEvt.Info.Sender = types.NewJID("88776655", types.HiddenUserServer)
	grpEvt.Info.SenderAlt = types.NewJID("15557654321", types.DefaultUserServer)
	grpEvt.Info.IsGroup = true

	grpMsg, ok := DecodeMessage(nil, grpEvt)
	if !ok {
		t.Fatal("expected DecodeMessage to accept group message")
	}
	if grpMsg.SenderAlt != "15557654321@s.whatsapp.net" || grpMsg.ChatAlt != "" {
		t.Fatalf("unexpected group alt JIDs: senderAlt=%q chatAlt=%q", grpMsg.SenderAlt, grpMsg.ChatAlt)
	}
}

func TestDecodeMessageRejectsSKDMOnlyGroupEvent(t *testing.T) {
	chat := types.NewJID("1203630001", types.GroupServer)
	sender := types.NewJID("88776655", types.HiddenUserServer)

	skdmOnly := &events.Message{
		Message: &waE2E.Message{
			SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
				GroupID:                             proto.String(chat.String()),
				AxolotlSenderKeyDistributionMessage: []byte{1, 2, 3},
			},
			MessageContextInfo: &waE2E.MessageContextInfo{},
		},
	}
	skdmOnly.Info.ID = "skdm-only-1"
	skdmOnly.Info.Chat = chat
	skdmOnly.Info.Sender = sender
	skdmOnly.Info.IsGroup = true

	if msg, ok := DecodeMessage(nil, skdmOnly); ok {
		t.Fatalf("expected DecodeMessage to reject SKDM-only group event, got %+v", msg)
	}

	combined := &events.Message{
		Message: &waE2E.Message{
			SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
				GroupID:                             proto.String(chat.String()),
				AxolotlSenderKeyDistributionMessage: []byte{1, 2, 3},
			},
			Conversation: proto.String("help"),
		},
	}
	combined.Info.ID = "skdm-combined-1"
	combined.Info.Chat = chat
	combined.Info.Sender = sender
	combined.Info.IsGroup = true

	msg, ok := DecodeMessage(nil, combined)
	if !ok || msg.Text != "help" {
		t.Fatalf("expected DecodeMessage to accept combined SKDM+Conversation event, got ok=%v text=%q", ok, msg.Text)
	}
}
