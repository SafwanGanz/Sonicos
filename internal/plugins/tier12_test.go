package plugins

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/SafwanGanz/Sonicos/internal/functions/moderation"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	_ "github.com/mattn/go-sqlite3"
)

func newTierTestSQLStore(t *testing.T) *moderation.SQLStore {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite3: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s, err := moderation.NewSQLStore(context.Background(), db, "sqlite3")
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	return s
}

type fakeAccountService struct {
	pinned    []string
	unpinned  []string
	joined    []string
	selfPhoto []byte
	privacy   map[string]string
}

func (f *fakeAccountService) PinMessage(_ context.Context, _ string, _ string, messageID string, _ bool, pin bool, _ uint32) error {
	if pin {
		f.pinned = append(f.pinned, messageID)
	} else {
		f.unpinned = append(f.unpinned, messageID)
	}
	return nil
}

func (f *fakeAccountService) JoinGroupByLink(_ context.Context, codeOrURL string) (string, error) {
	f.joined = append(f.joined, codeOrURL)
	return "120363999@g.us", nil
}

func (f *fakeAccountService) SetSelfPhoto(_ context.Context, jpegData []byte) error {
	f.selfPhoto = jpegData
	return nil
}

func (f *fakeAccountService) GetPrivacySettings(_ context.Context) (map[string]string, error) {
	if f.privacy == nil {
		f.privacy = map[string]string{"lastseen": "contacts", "online": "match_last_seen", "pp": "contacts", "status": "contacts", "groupadd": "all", "calls": "all", "readreceipts": "all"}
	}
	return f.privacy, nil
}

func (f *fakeAccountService) SetPrivacySetting(_ context.Context, setting, value string) (map[string]string, error) {
	if f.privacy == nil {
		f.privacy = map[string]string{}
	}
	f.privacy[strings.ToLower(setting)] = value
	return f.privacy, nil
}

type staticMemMediaSource struct {
	att command.Attachment
}

func (s staticMemMediaSource) Download(_ context.Context) (command.Attachment, error) {
	return s.att, nil
}

func TestTier1ModerationWarnAntiTagAntiForeignAndGuards(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	ctx := context.Background()
	store := newTierTestSQLStore(t)

	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    "1203630001@g.us",
			Name:   "Test Group",
			BotJID: "15550009999@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550009999@s.whatsapp.net", IsAdmin: true},
				{JID: "15550000002@s.whatsapp.net", PhoneNumber: "15550000002@s.whatsapp.net"},
			},
		},
	}

	adminMsg := command.Message{
		Chat:            "1203630001@g.us",
		Group:           true,
		Sender:          "15550000001@s.whatsapp.net",
		GroupService:    grp,
		ModerationStore: store,
	}

	// Set warnlimit to 2, warn member twice -> auto-kick
	var last command.Reply
	_ = warnLimitCmd(ctx, adminMsg, []string{"2"}, func(_ context.Context, r command.Reply) error { last = r; return nil })
	warnTarget := adminMsg
	warnTarget.MentionedJIDs = []string{"15550000002@s.whatsapp.net"}
	if err := warnMemberCmd(ctx, warnTarget, []string{"@15550000002", "spam"}, func(_ context.Context, r command.Reply) error { last = r; return nil }); err != nil {
		t.Fatalf("warn #1: %v", err)
	}
	if !strings.Contains(last.Text, "1/2") {
		t.Fatalf("expected 1/2 warning, got %q", last.Text)
	}
	if err := warnMemberCmd(ctx, warnTarget, []string{"@15550000002", "spam2"}, func(_ context.Context, r command.Reply) error { last = r; return nil }); err != nil {
		t.Fatalf("warn #2: %v", err)
	}
	if len(grp.kicked) != 1 || grp.kicked[0] != "15550000002@s.whatsapp.net" {
		t.Fatalf("expected member kicked at warnlimit, got kicked=%v", grp.kicked)
	}

	// Anti-Tag limit=3, mode=delete -> deletes message with 3 mentions
	_ = antiTagCmd(ctx, adminMsg, []string{"on"}, func(_ context.Context, _ command.Reply) error { return nil })
	_ = antiTagCmd(ctx, adminMsg, []string{"limit", "3"}, func(_ context.Context, _ command.Reply) error { return nil })
	_ = antiTagCmd(ctx, adminMsg, []string{"mode", "delete"}, func(_ context.Context, _ command.Reply) error { return nil })

	spamMsg := command.Message{
		ID:              "tag-msg-1",
		Chat:            "1203630001@g.us",
		Group:           true,
		Sender:          "15550000002@s.whatsapp.net",
		MentionedJIDs:   []string{"a@s.whatsapp.net", "b@s.whatsapp.net", "c@s.whatsapp.net"},
		GroupService:    grp,
		ModerationStore: store,
	}
	if _, err := moderateGroup(ctx, spamMsg, func(_ context.Context, r command.Reply) error { last = r; return nil }); err != nil {
		t.Fatalf("moderateGroup anti-tag: %v", err)
	}
	if len(grp.revoked) != 1 || grp.revoked[0] != "tag-msg-1" {
		t.Fatalf("expected mass-tag message revoked, got %v", grp.revoked)
	}

	// Anti-Foreign allow + on
	_ = antiForeignCmd(ctx, adminMsg, []string{"allow", "1", "91"}, func(_ context.Context, _ command.Reply) error { return nil })
	_ = antiForeignCmd(ctx, adminMsg, []string{"on"}, func(_ context.Context, _ command.Reply) error { return nil })
	_ = antiDemoteCmd(ctx, adminMsg, []string{"on"}, func(_ context.Context, _ command.Reply) error { return nil })
	_ = antiPromoteCmd(ctx, adminMsg, []string{"on"}, func(_ context.Context, _ command.Reply) error { return nil })

	sh, err := store.GetShields(ctx, "1203630001@g.us")
	if err != nil {
		t.Fatalf("GetShields: %v", err)
	}
	if !sh.AntiTag || !sh.AntiForeign || len(sh.AntiForeignAllow) != 2 || !sh.AntiDemote || !sh.AntiPromote {
		t.Fatalf("unexpected shields: %+v", sh)
	}
}

func TestAFKAndFAQWatchers(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	ctx := context.Background()
	store := newTierTestSQLStore(t)

	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:  "1203630001@g.us",
			Name: "Builders Hub",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550000002@s.whatsapp.net"},
			},
		},
	}

	// 1. AFK set, mention notification, and auto-clear on return
	alice := command.Message{
		Chat:            "1203630001@g.us",
		Group:           true,
		Sender:          "15550000002@s.whatsapp.net",
		SenderName:      "Alice",
		GroupService:    grp,
		ModerationStore: store,
	}
	var replies []string
	collect := func(_ context.Context, r command.Reply) error {
		if r.Text != "" {
			replies = append(replies, r.Text)
		}
		return nil
	}
	_ = afkCmd(ctx, alice, []string{"sleeping"}, collect)

	bob := command.Message{
		Chat:            "1203630001@g.us",
		Group:           true,
		Sender:          "15550000001@s.whatsapp.net",
		SenderName:      "Bob",
		Text:            "Hey @15550000002 check this",
		MentionedJIDs:   []string{"15550000002@s.whatsapp.net"},
		GroupService:    grp,
		ModerationStore: store,
	}
	_ = watchAFK(ctx, bob, collect)
	if len(replies) < 2 || !strings.Contains(replies[len(replies)-1], "sleeping") {
		t.Fatalf("expected AFK mention notice, got %v", replies)
	}

	aliceBack := alice
	aliceBack.Text = "im back"
	_ = watchAFK(ctx, aliceBack, collect)
	if !strings.Contains(replies[len(replies)-1], "Welcome back") {
		t.Fatalf("expected welcome back message, got %v", replies)
	}

	// 2. FAQ keyword + alias + regex + greeting suppression + silent non-match
	_ = faqCmd(ctx, bob, []string{"add", "hi,hello", "|", "Hello {{user}}!"}, collect)
	_ = faqCmd(ctx, bob, []string{"add", "rules,rule", "|", "Be nice in {{group}}."}, collect)
	_ = faqCmd(ctx, bob, []string{"regex", `(?i)doc\s+(\d+)`, "|", "Opening doc #{{match1}}"}, collect)

	replies = nil
	msgBoth := alice
	msgBoth.Text = "hi, what are the rule?"
	_ = watchFAQ(ctx, msgBoth, collect)
	if len(replies) != 1 || !strings.Contains(replies[0], "Be nice in Builders Hub.") || strings.Contains(replies[0], "Hello") {
		t.Fatalf("expected greeting suppressed in favor of rules FAQ, got %v", replies)
	}

	replies = nil
	msgRegex := alice
	msgRegex.Text = "please show doc 42"
	_ = watchFAQ(ctx, msgRegex, collect)
	if len(replies) != 1 || replies[0] != "Opening doc #42" {
		t.Fatalf("expected regex FAQ match, got %v", replies)
	}

	replies = nil
	msgUnmatched := alice
	msgUnmatched.Text = "random conversation message"
	_ = watchFAQ(ctx, msgUnmatched, collect)
	if len(replies) != 0 {
		t.Fatalf("expected silent non-match in group, got %v", replies)
	}
}

func TestUtilitiesPollPinFullPPGamesAndSTT(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	t.Cleanup(func() { privacy.Default().ResetForTest() })
	ctx := context.Background()
	store := newTierTestSQLStore(t)
	acct := &fakeAccountService{}
	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:  "1203630001@g.us",
			Name: "Alpha Group",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", PhoneNumber: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550000002@s.whatsapp.net", PhoneNumber: "15550000002@s.whatsapp.net"},
			},
		},
	}

	baseMsg := command.Message{
		Chat:            "1203630001@g.us",
		Group:           true,
		Sender:          "15550000001@s.whatsapp.net",
		QuotedMessageID: "q-123",
		QuotedSender:    "15550000002@s.whatsapp.net",
		GroupService:    grp,
		AccountService:  acct,
		ModerationStore: store,
	}

	// Calc
	var r command.Reply
	_ = calcCmd(ctx, baseMsg, []string{"(2+3)*sqrt(49)"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if !strings.Contains(r.Text, "35") {
		t.Fatalf("expected 35 from calc, got %q", r.Text)
	}

	// QR generate + ReadQR round-trip
	_ = qrCmd(ctx, baseMsg, []string{"https://sonicos.dev/test"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if r.Image == nil || len(r.Image.Data) == 0 {
		t.Fatal("expected QR PNG image")
	}
	qrMsg := baseMsg
	qrMsg.MediaSource = staticMemMediaSource{att: command.Attachment{Kind: command.MediaImage, MIMEType: "image/png", Data: r.Image.Data}}
	_ = readQRCmd(ctx, qrMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if !strings.Contains(r.Text, "https://sonicos.dev/test") {
		t.Fatalf("expected decoded QR URL, got %q", r.Text)
	}

	// FullPP from wide 200x100 JPEG -> 640x640 JPEG
	wideImg := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			wideImg.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	_ = jpeg.Encode(&jpgBuf, wideImg, nil)
	ppMsg := baseMsg
	ppMsg.MediaSource = staticMemMediaSource{att: command.Attachment{Kind: command.MediaImage, MIMEType: "image/jpeg", Data: jpgBuf.Bytes()}}
	_ = fullPPCmd(ctx, ppMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	decodedPP, _, err := image.Decode(bytes.NewReader(acct.selfPhoto))
	if err != nil || decodedPP.Bounds().Dx() != 640 || decodedPP.Bounds().Dy() != 640 {
		t.Fatalf("expected 640x640 fullpp JPEG, err=%v bounds=%v", err, decodedPP)
	}

	// Poll, Pin/Unpin, JoinGC, VCF, Privacy, AntiEdit, AntiCall, Top Auto
	_ = pollCmd(ctx, baseMsg, []string{"Pizza?", "|", "Yes", "|", "No", "--multi"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if r.Poll == nil || r.Poll.Name != "Pizza?" || len(r.Poll.Options) != 2 || r.Poll.SelectableCount != 0 {
		t.Fatalf("unexpected poll reply: %+v", r.Poll)
	}

	_ = pinMessageCmd(ctx, baseMsg, []string{"24h"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	_ = unpinMessageCmd(ctx, baseMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if len(acct.pinned) != 1 || len(acct.unpinned) != 1 {
		t.Fatalf("expected pin and unpin calls, got pinned=%v unpinned=%v", acct.pinned, acct.unpinned)
	}

	_ = joinGroupCmd(ctx, baseMsg, []string{"https://chat.whatsapp.com/ABC123"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if len(acct.joined) != 1 || !strings.Contains(r.Text, "120363999@g.us") {
		t.Fatalf("unexpected joingc result: %q joined=%v", r.Text, acct.joined)
	}

	_ = vcfCmd(ctx, baseMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if r.Document == nil || !strings.Contains(string(r.Document.Data), "BEGIN:VCARD") {
		t.Fatalf("expected vCard document, got %+v", r.Document)
	}

	_ = accountPrivacyCmd(ctx, baseMsg, []string{"lastseen", "none"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if acct.privacy["lastseen"] != "none" {
		t.Fatalf("expected privacy lastseen=none, got %v", acct.privacy)
	}

	_ = antiEditCmd(ctx, baseMsg, []string{"here"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	_ = antiCallCmd(ctx, baseMsg, []string{"on"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if !privacy.Default().IsAntiEditChatEnabled("1203630001@g.us") || !privacy.Default().Config().AntiCallEnabled {
		t.Fatal("expected antiedit and anticall enabled")
	}

	_ = groupTopCmd(ctx, baseMsg, []string{"auto", "daily"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if acts, _ := store.ListScheduledActions(ctx, "1203630001@g.us"); len(acts) != 1 || acts[0].Action != "top_daily" {
		t.Fatalf("expected top_daily scheduled action, got %+v", acts)
	}

	// Games: TTT vs bot + coinflip + dice
	_ = tttCmd(ctx, baseMsg, []string{"bot"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if !strings.Contains(r.Text, "Tic-Tac-Toe Started") {
		t.Fatalf("expected ttt start, got %q", r.Text)
	}
	_ = tttCmd(ctx, baseMsg, []string{"5"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	_ = tttCmd(ctx, baseMsg, []string{"quit"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	_ = coinflipCmd(ctx, baseMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	_ = diceCmd(ctx, baseMsg, []string{"2d6"}, func(_ context.Context, rep command.Reply) error { r = rep; return nil })
	if !strings.Contains(r.Text, "2d6") {
		t.Fatalf("expected dice 2d6 output, got %q", r.Text)
	}

	// STT mocked via httptest.Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasSuffix(req.URL.Path, "/audio/transcriptions") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"text":"Hello from voice note"}`))
	}))
	defer ts.Close()
	ai.Default().ApplyConfig(ai.Settings{GroqAPIKey: "test-groq-key"})
	ai.Default().SetGroqBaseForTest(ts.URL)
	sttMsg := baseMsg
	sttMsg.QuotedMedia = staticMemMediaSource{att: command.Attachment{Kind: command.MediaAudio, MIMEType: "audio/ogg; codecs=opus", Data: []byte("OggSfakeaudio")}}
	if err := sttCmd(ctx, sttMsg, nil, func(_ context.Context, rep command.Reply) error { r = rep; return nil }); err != nil {
		t.Fatalf("sttCmd: %v", err)
	}
	if !strings.Contains(r.Text, "Hello from voice note") {
		t.Fatalf("expected transcript reply, got %q", r.Text)
	}
}
