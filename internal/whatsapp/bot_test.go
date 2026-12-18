package whatsapp

import (
	"testing"
	"time"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/proto/waWa6"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"github.com/polymorfa/hypermeow/util/keys"
	"google.golang.org/protobuf/proto"
)

func TestBuildCallUnmuteNode(t *testing.T) {
	creator := types.NewJID("15550000001", types.HiddenUserServer)
	node, err := buildCallUnmuteNode("call-id", creator, "request-id")
	if err != nil {
		t.Fatalf("build unmute node: %v", err)
	}
	if node.Tag != "call" || node.Attrs["to"] != types.NewJID("call-id", "call") || node.Attrs["id"] != "request-id" {
		t.Fatalf("unexpected call wrapper: %+v", node)
	}

	children, ok := node.Content.([]waBinary.Node)
	if !ok || len(children) != 1 {
		t.Fatalf("expected one mute action, got %#v", node.Content)
	}
	action := children[0]
	if action.Tag != "mute_v2" ||
		action.Attrs["call-id"] != "call-id" ||
		action.Attrs["call-creator"] != creator ||
		action.Attrs["mute-state"] != "0" {
		t.Fatalf("unexpected unmute action: %+v", action)
	}
}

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
