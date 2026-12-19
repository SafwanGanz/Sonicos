package whatsapp

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/queue"
	_ "github.com/mattn/go-sqlite3"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/proto/waWa6"
	"github.com/polymorfa/hypermeow/proto/waWeb"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"github.com/polymorfa/hypermeow/util/keys"
	"google.golang.org/protobuf/proto"
)

func TestShouldIgnoreIncomingMessageSkewAndOfflineExpiry(t *testing.T) {
	base := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	now := base
	b := &Bot{
		acceptAfter: base,
		now:         func() time.Time { return now },
	}

	makeEvt := func(ts time.Time) *events.Message {
		evt := &events.Message{}
		evt.Info.Chat = types.NewJID("12345", types.GroupServer)
		evt.Info.Timestamp = ts
		return evt
	}

	// Message within 15s skew tolerance must be accepted.
	if reason, ignore := b.shouldIgnoreIncomingMessage(makeEvt(base.Add(-10 * time.Second))); ignore {
		t.Fatalf("expected message within skew tolerance to be accepted, got ignore=%v reason=%s", ignore, reason)
	}

	// Message older than 15s skew tolerance must be rejected.
	if reason, ignore := b.shouldIgnoreIncomingMessage(makeEvt(base.Add(-20 * time.Second))); !ignore || reason != "before_connect" {
		t.Fatalf("expected old message to be ignored as before_connect, got ignore=%v reason=%s", ignore, reason)
	}

	// Stuck offline sync should auto-expire after offlineSyncMaxAge.
	b.markOfflineSyncStarted(10)
	now = base.Add(35 * time.Second)
	b.acceptAfter = now
	if reason, ignore := b.shouldIgnoreIncomingMessage(makeEvt(now)); ignore {
		t.Fatalf("expected live message after offline sync expiry to be accepted, got ignore=%v reason=%s", ignore, reason)
	}
}

func TestLoginClientPayloadUsesAndroidOnLoginAndWebOnRegistration(t *testing.T) {
	idKey := keys.NewKeyPair()
	preKey := keys.NewPreKey(1)
	preKey.Signature = new([64]byte)
	unlinked := &store.Device{
		RegistrationID: 12345,
		IdentityKey:    idKey,
		SignedPreKey:   preKey,
	}

	regPayload := loginClientPayload(unlinked)
	if regPayload == nil || regPayload.GetUserAgent().GetPlatform() != waWa6.ClientPayload_UserAgent_WEB || regPayload.GetWebInfo() == nil || regPayload.GetDevicePairingData() == nil {
		t.Fatalf("expected unlinked registration payload to remain WEB with WebInfo and pairing data, got %+v", regPayload)
	}

	jid := types.NewJID("15551234567", types.DefaultUserServer)
	jid.Device = 5
	linked := &store.Device{ID: &jid}
	loginPayload := loginClientPayload(linked)
	if loginPayload == nil {
		t.Fatal("expected non-nil login payload")
	}
	if got := loginPayload.GetUserAgent().GetPlatform(); got != waWa6.ClientPayload_UserAgent_ANDROID {
		t.Fatalf("expected login UserAgent platform ANDROID, got %v", got)
	}
	if loginPayload.GetWebInfo() != nil {
		t.Fatalf("expected login WebInfo to be omitted (nil), got %+v", loginPayload.GetWebInfo())
	}
	if loginPayload.GetUsername() != 15551234567 || loginPayload.GetDevice() != 5 {
		t.Fatalf("unexpected login username/device: username=%d device=%d", loginPayload.GetUsername(), loginPayload.GetDevice())
	}
	// Ensure store.BaseClientPayload global remains untouched.
	if store.BaseClientPayload.GetUserAgent().GetPlatform() != waWa6.ClientPayload_UserAgent_WEB || store.BaseClientPayload.GetWebInfo() == nil {
		t.Fatalf("BaseClientPayload must not be mutated globally")
	}
}

func TestHandleEventRemembersOfflineViewOnceWithoutExecuting(t *testing.T) {
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	b := &Bot{
		voCache:     newViewOnceCache(),
		queue:       make(chan *events.Message, 4),
		acceptAfter: now,
		now:         func() time.Time { return now },
	}
	chat := types.NewJID("1203630001", types.GroupServer)
	evt := (&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: types.NewJID("15550002222", types.HiddenUserServer), IsGroup: true},
			ID:            "vo-offline-1",
			Timestamp:     now.Add(-2 * time.Minute),
		},
		RawMessage: &waE2E.Message{
			ViewOnceMessageV2: &waE2E.FutureProofMessage{
				Message: &waE2E.Message{
					ImageMessage: &waE2E.ImageMessage{
						Mimetype:      proto.String("image/jpeg"),
						DirectPath:    proto.String("/v/t62/offline-vo"),
						MediaKey:      []byte{1, 2, 3, 4},
						FileEncSHA256: []byte{5, 6, 7, 8},
					},
				},
			},
		},
	}).UnwrapRaw()

	b.handleEvent(t.Context())(evt)
	if len(b.queue) != 0 {
		t.Fatalf("expected offline message not to enqueue for command execution, got %d", len(b.queue))
	}
	cached, ok := b.voCache.Lookup(t.Context(), nil, chat.String(), "", "vo-offline-1")
	if !ok || cached.GetImageMessage().GetDirectPath() != "/v/t62/offline-vo" {
		t.Fatalf("expected offline view-once to be cached in voCache, ok=%v cached=%+v", ok, cached)
	}
}

func openBotTestQueue(t *testing.T) (*sql.DB, *queue.Queue) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite3: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q, err := queue.New(context.Background(), db, "sqlite3", logger)
	if err != nil {
		t.Fatalf("queue.New: %v", err)
	}
	return db, q
}

func TestHandleEventSkipsSKDMAndDeliversRealGroupMessage(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	db, q := openBotTestQueue(t)
	b := &Bot{
		queue:       make(chan *events.Message, 8),
		jobs:        q,
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		acceptAfter: now.Add(-time.Minute),
		now:         func() time.Time { return now },
	}
	handle := b.handleEvent(t.Context())
	groupJID := types.NewJID("1203639999", types.GroupServer)
	senderJID := types.NewJID("181729092481146", types.HiddenUserServer)

	// 1. SKDM-only pkmsg sibling arrives first with same message ID.
	skdmOnly := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: groupJID, Sender: senderJID, IsGroup: true},
			ID:            "msg-1",
			Timestamp:     now,
		},
		Message: &waE2E.Message{
			SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
				GroupID:                             proto.String(groupJID.String()),
				AxolotlSenderKeyDistributionMessage: []byte{1, 2, 3},
			},
			MessageContextInfo: &waE2E.MessageContextInfo{},
		},
	}
	handle(skdmOnly)

	if len(b.queue) != 0 {
		t.Fatalf("expected SKDM-only event not to enqueue, got len=%d", len(b.queue))
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sonicos_message_jobs WHERE chat_jid = ? AND message_id = ?`, groupJID.String(), "msg-1").Scan(&count); err != nil {
		t.Fatalf("query message jobs: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected SKDM-only event not to claim sonicos_message_jobs slot, got count=%d", count)
	}

	// 2. Sibling skmsg command with the SAME (groupJID, "msg-1") arrives next.
	realCmd := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: groupJID, Sender: senderJID, IsGroup: true},
			ID:            "msg-1",
			Timestamp:     now,
		},
		Message: &waE2E.Message{
			Conversation: proto.String("dl https://example.com"),
		},
	}
	handle(realCmd)

	if len(b.queue) != 1 {
		t.Fatalf("expected real sibling command to enqueue, got len=%d", len(b.queue))
	}
	delivered := <-b.queue
	if delivered.Message.GetConversation() != "dl https://example.com" {
		t.Fatalf("unexpected delivered message: %+v", delivered.Message)
	}

	// 3. Non-revoke / non-edit ProtocolMessage must also be ignored and not claim slot.
	protoOnly := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: groupJID, Sender: senderJID, IsGroup: true},
			ID:            "msg-2",
			Timestamp:     now,
		},
		Message: &waE2E.Message{
			ProtocolMessage: &waE2E.ProtocolMessage{
				Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum(),
			},
		},
	}
	handle(protoOnly)
	if len(b.queue) != 0 {
		t.Fatalf("expected non-actionable ProtocolMessage not to enqueue, got len=%d", len(b.queue))
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sonicos_message_jobs WHERE chat_jid = ? AND message_id = ?`, groupJID.String(), "msg-2").Scan(&count); err != nil {
		t.Fatalf("query msg-2: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected ProtocolMessage not to claim sonicos_message_jobs slot, got count=%d", count)
	}

	// 4. Combined event carrying both SKDM and Conversation MUST be delivered.
	combined := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: groupJID, Sender: senderJID, IsGroup: true},
			ID:            "msg-3",
			Timestamp:     now,
		},
		Message: &waE2E.Message{
			SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
				GroupID:                             proto.String(groupJID.String()),
				AxolotlSenderKeyDistributionMessage: []byte{4, 5, 6},
			},
			Conversation: proto.String("help"),
		},
	}
	handle(combined)
	if len(b.queue) != 1 {
		t.Fatalf("expected combined SKDM+Conversation event to enqueue, got len=%d", len(b.queue))
	}
}

func TestHandlePlaceholderResendDeliversLiveCommand(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 5, 0, 0, time.UTC)
	b := &Bot{
		queue:       make(chan *events.Message, 4),
		acceptAfter: now.Add(-time.Minute),
		now:         func() time.Time { return now },
	}
	chat := types.NewJID("1203639999", types.GroupServer)
	sender := types.NewJID("181729092481146", types.HiddenUserServer)

	fresh := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true},
			ID:            "pdo-live-1",
			Timestamp:     now.Add(-5 * time.Second),
		},
		SourceWebMsg:         &waWeb.WebMessageInfo{},
		UnavailableRequestID: "req-live-1",
		Message:              &waE2E.Message{Conversation: proto.String("!ping")},
	}
	b.handlePlaceholderResend(t.Context(), fresh)

	if len(b.queue) != 1 {
		t.Fatalf("expected fresh placeholder resend to enqueue, got len=%d", len(b.queue))
	}
	enqueued := <-b.queue
	if enqueued.UnavailableRequestID != "" || enqueued.SourceWebMsg != nil {
		t.Fatalf("expected resend/web markers cleared, got reqID=%q web=%v", enqueued.UnavailableRequestID, enqueued.SourceWebMsg)
	}
	if decoded, ok := DecodeMessage(nil, enqueued); !ok || decoded.Text != "!ping" {
		t.Fatalf("expected DecodeMessage to accept recovered command, got ok=%v text=%q", ok, decoded.Text)
	}

	// Old placeholder (> 2m old, even if within acceptAfter) must NOT be delivered.
	b.acceptAfter = now.Add(-10 * time.Minute)
	tooOld := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true},
			ID:            "pdo-old-1",
			Timestamp:     now.Add(-3 * time.Minute),
		},
		SourceWebMsg:         &waWeb.WebMessageInfo{},
		UnavailableRequestID: "req-old-1",
		Message:              &waE2E.Message{Conversation: proto.String("!ping")},
	}
	b.handlePlaceholderResend(t.Context(), tooOld)
	if len(b.queue) != 0 {
		t.Fatalf("expected old placeholder resend not to enqueue, got len=%d", len(b.queue))
	}

	// Pre-connect placeholder must NOT be delivered.
	b.acceptAfter = now
	preConnect := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true},
			ID:            "pdo-pre-1",
			Timestamp:     now.Add(-30 * time.Second),
		},
		SourceWebMsg:         &waWeb.WebMessageInfo{},
		UnavailableRequestID: "req-pre-1",
		Message:              &waE2E.Message{Conversation: proto.String("!ping")},
	}
	b.handlePlaceholderResend(t.Context(), preConnect)
	if len(b.queue) != 0 {
		t.Fatalf("expected pre-connect placeholder resend not to enqueue, got len=%d", len(b.queue))
	}
}

func TestSweepOnceSkipsWhenDisconnected(t *testing.T) {
	db, q := openBotTestQueue(t)
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:    types.NewJID("1203639999", types.GroupServer),
				Sender:  types.NewJID("181729092481146", types.HiddenUserServer),
				IsGroup: true,
			},
			ID:        "pending-1",
			Timestamp: time.Now().UTC(),
		},
		Message: &waE2E.Message{Conversation: proto.String("!ping")},
	}
	inserted, err := q.Enqueue(t.Context(), evt)
	if err != nil || !inserted {
		t.Fatalf("q.Enqueue: inserted=%v err=%v", inserted, err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := &Bot{
		jobs:    q,
		jobProc: queue.NewProcessor(q, func(context.Context, *events.Message) error { t.Fatal("handler must not run while disconnected"); return nil }, logger),
		workers: 2,
		logger:  logger,
	}
	b.sweepOnce(t.Context())

	var status string
	var attempts int
	if err := db.QueryRow(`SELECT status, attempts FROM sonicos_message_jobs WHERE message_id = 'pending-1'`).Scan(&status, &attempts); err != nil {
		t.Fatalf("query pending job: %v", err)
	}
	if status != "pending" || attempts != 0 {
		t.Fatalf("expected job to stay pending(0) while disconnected, got %s(%d)", status, attempts)
	}
}
