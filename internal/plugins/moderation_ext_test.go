package plugins

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

type memIdemp struct{}

func (memIdemp) Begin(context.Context, string) (string, bool, error) { return "tok", true, nil }
func (memIdemp) Complete(context.Context, string, string) error      { return nil }
func (memIdemp) Release(context.Context, string, string) error       { return nil }
func (memIdemp) Close() error                                        { return nil }

type fakeModGroupService struct {
	command.GroupService
	info    command.GroupInfo
	revoked []string
	kicked  []string
}

func (f *fakeModGroupService) GetInfo(_ context.Context, _ string) (command.GroupInfo, error) {
	return f.info, nil
}

func (f *fakeModGroupService) RevokeMessage(_ context.Context, _ string, _ string, messageID string) error {
	f.revoked = append(f.revoked, messageID)
	return nil
}

func (f *fakeModGroupService) UpdateParticipants(_ context.Context, _ string, targets []string, action command.ParticipantAction) error {
	if action == command.ParticipantRemove {
		f.kicked = append(f.kicked, targets...)
	}
	return nil
}

type stubInactiveStore struct {
	command.ModerationStore
	rows []command.ActivityEntry
}

func (s *stubInactiveStore) GetInactiveActivity(_ context.Context, _ string, _ int64, _ int) ([]command.ActivityEntry, error) {
	return s.rows, nil
}

func TestShouldBlockLinkAndFindBlockedWord(t *testing.T) {
	shields := command.GroupShields{
		AntiLink:      true,
		AntiLinkAllow: []string{"youtube.com", "github.com"},
	}
	if blocked, _ := shouldBlockLink("Check https://gist.github.com/test", shields); blocked {
		t.Fatal("expected subdomain of github.com to be allowed")
	}
	if blocked, host := shouldBlockLink("Join https://evil-phish.example/free", shields); !blocked || host != "evil-phish.example" {
		t.Fatalf("expected unlisted link blocked, got blocked=%v host=%q", blocked, host)
	}

	blockOnly := command.GroupShields{
		AntiLink:      true,
		AntiLinkAllow: []string{"safe.bad.org"},
		AntiLinkBlock: []string{"bad.org"},
	}
	if blocked, _ := shouldBlockLink("See https://safe.bad.org/docs and https://other.net", blockOnly); blocked {
		t.Fatal("expected allowlist and unlisted domain pass when AntiLinkBlock is specific")
	}
	if blocked, _ := shouldBlockLink("Visit bad.org/promo", blockOnly); !blocked {
		t.Fatal("expected bare domain in AntiLinkBlock to be blocked")
	}

	wordShields := command.GroupShields{
		AntiWord:     true,
		AntiWordList: []string{"ass", "bad phrase"},
	}
	if _, ok := findBlockedWord("Welcome to math class today", wordShields); ok {
		t.Fatal("word boundary check should not match 'class' for 'ass'")
	}
	if w, ok := findBlockedWord("No bad phrase! please", wordShields); !ok || w != "bad phrase" {
		t.Fatalf("expected multi-word phrase match, got %q %v", w, ok)
	}
}

func TestCountRecognizedLinks(t *testing.T) {
	tests := []struct {
		text string
		want int
	}{
		{text: "no links here", want: 0},
		{text: "https://one.example", want: 1},
		{text: "https://one.example www.two.example https://three.example/path", want: 3},
		{text: "https://one.example,https://two.example,https://three.example", want: 3},
	}
	for _, tt := range tests {
		if got := countRecognizedLinks(tt.text); got != tt.want {
			t.Errorf("countRecognizedLinks(%q) = %d, want %d", tt.text, got, tt.want)
		}
	}
}

func TestExtendedShieldEnforcementModesAndWarnLimit(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()

	owner.Set([]string{"15550009999"})
	owner.SetMode("public")

	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    "1203630001@g.us",
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550008888@s.whatsapp.net", IsAdmin: true},
				{JID: "15550007777@s.whatsapp.net"},
			},
		},
	}

	var replies []string
	replyFn := func(_ context.Context, r command.Reply) error {
		if r.Text != "" {
			replies = append(replies, r.Text)
		}
		return nil
	}
	adminMsg := command.Message{
		Chat:            grp.info.JID,
		Sender:          "15550008888@s.whatsapp.net",
		Group:           true,
		GroupService:    grp,
		ModerationStore: store,
	}

	_ = warnLimitCmd(ctx, adminMsg, []string{"2"}, replyFn)
	_ = antiLinkCmd(ctx, adminMsg, []string{"on"}, replyFn)
	_ = antiLinkCmd(ctx, adminMsg, []string{"mode", "delete"}, replyFn)
	_ = antiLinkCmd(ctx, adminMsg, []string{"allow", "youtube.com"}, replyFn)
	_ = antiWordCmd(ctx, adminMsg, []string{"add", "spoiler"}, replyFn)
	_ = antiStatusCmd(ctx, adminMsg, []string{"on"}, replyFn)

	memberBase := command.Message{
		Chat:            grp.info.JID,
		Sender:          "15550007777@s.whatsapp.net",
		Group:           true,
		GroupService:    grp,
		ModerationStore: store,
	}

	// Allowed domain does not revoke.
	mOK := memberBase
	mOK.ID = "m1"
	mOK.Text = "Watch https://youtube.com/watch?v=123"
	_, _ = moderateGroup(ctx, mOK, replyFn)
	if len(grp.revoked) != 0 {
		t.Fatalf("expected allowed link not revoked, got %v", grp.revoked)
	}

	// Unlisted link in delete mode revokes without adding a strike.
	mLink := memberBase
	mLink.ID = "m2"
	mLink.Text = "Visit https://spam.example.com"
	_, _ = moderateGroup(ctx, mLink, replyFn)
	if len(grp.revoked) != 1 || grp.revoked[0] != "m2" {
		t.Fatalf("expected link revoked, got %v", grp.revoked)
	}
	if strikes, _ := store.GetStrikes(ctx, grp.info.JID, "15550007777"); strikes != 0 {
		t.Fatalf("expected 0 strikes in delete mode, got %d", strikes)
	}

	// Status mention in default delete mode revokes.
	mStatus := memberBase
	mStatus.ID = "m3"
	mStatus.IsGroupStatus = true
	_, _ = moderateGroup(ctx, mStatus, replyFn)
	if len(grp.revoked) != 2 || grp.revoked[1] != "m3" {
		t.Fatalf("expected group status revoked, got %v", grp.revoked)
	}

	// Blocked word twice hits warnlimit=2 and kicks.
	mWord1 := memberBase
	mWord1.ID = "m4"
	mWord1.Text = "Here is a spoiler!"
	_, _ = moderateGroup(ctx, mWord1, replyFn)
	mWord2 := memberBase
	mWord2.ID = "m5"
	mWord2.Text = "Another spoiler!"
	_, _ = moderateGroup(ctx, mWord2, replyFn)
	if len(grp.kicked) != 1 || grp.kicked[0] != memberBase.Sender {
		t.Fatalf("expected member kicked at warnlimit=2, got %v", grp.kicked)
	}
}

func TestAntiLinkThreeURLsBlacklistsAndRemovesSender(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")

	groupJID := "1203630001@g.us"
	sender := "15550007777@s.whatsapp.net"
	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    groupJID,
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: sender},
			},
		},
	}
	if err := store.SetShield(ctx, groupJID, "anti_link", "1"); err != nil {
		t.Fatalf("enable anti-link: %v", err)
	}
	msg := command.Message{
		ID:              "flood-3-links",
		Chat:            groupJID,
		Sender:          sender,
		Group:           true,
		Text:            "https://one.example, https://two.example, https://three.example",
		GroupService:    grp,
		ModerationStore: store,
	}
	var replies []string
	replyFn := func(_ context.Context, reply command.Reply) error {
		replies = append(replies, reply.Text)
		return nil
	}
	if _, err := moderateGroup(ctx, msg, replyFn); err != nil {
		t.Fatalf("moderateGroup: %v", err)
	}
	if len(grp.kicked) != 1 || grp.kicked[0] != sender {
		t.Fatalf("expected only sender kicked, got %v", grp.kicked)
	}
	if len(grp.revoked) != 1 || grp.revoked[0] != msg.ID {
		t.Fatalf("expected offending message revoked, got %v", grp.revoked)
	}
	blacklisted, err := store.IsLinkBlacklisted(ctx, groupJID, []string{sender})
	if err != nil || !blacklisted {
		t.Fatalf("expected sender to be persistently blacklisted, got blacklisted=%v err=%v", blacklisted, err)
	}
	if strikes, err := store.GetStrikes(ctx, groupJID, jidUser(sender)); err != nil || strikes != 0 {
		t.Fatalf("link flood should not use warning strikes: strikes=%d err=%v", strikes, err)
	}
	if len(replies) == 0 || !strings.Contains(replies[len(replies)-1], "blacklisted") {
		t.Fatalf("expected blacklist confirmation reply, got %v", replies)
	}
}

func TestBlacklistedSenderIsRemovedForOneLinkEvenWhenAntiLinkIsOff(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")

	groupJID := "1203630001@g.us"
	sender := "15550007777@s.whatsapp.net"
	if err := store.AddLinkBlacklist(ctx, groupJID, []string{sender}, "admin"); err != nil {
		t.Fatalf("AddLinkBlacklist: %v", err)
	}
	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    groupJID,
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: sender},
			},
		},
	}
	var replies []string
	replyFn := func(_ context.Context, reply command.Reply) error {
		replies = append(replies, reply.Text)
		return nil
	}
	msg := command.Message{
		ID:              "blacklisted-one-link",
		Chat:            groupJID,
		Sender:          sender,
		Group:           true,
		Text:            "https://one.example",
		GroupService:    grp,
		ModerationStore: store,
	}
	if _, err := moderateGroup(ctx, msg, replyFn); err != nil {
		t.Fatalf("moderateGroup: %v", err)
	}
	if len(grp.kicked) != 1 || grp.kicked[0] != sender {
		t.Fatalf("expected blacklisted sender kicked with anti-link disabled, got %v", grp.kicked)
	}
	if len(grp.revoked) != 1 || grp.revoked[0] != msg.ID {
		t.Fatalf("expected one-link message revoked, got %v", grp.revoked)
	}

	other := msg
	other.ID = "other-user-link"
	other.Sender = "15550006666@s.whatsapp.net"
	other.Text = "https://one.example"
	if _, err := moderateGroup(ctx, other, replyFn); err != nil {
		t.Fatalf("watch other sender: %v", err)
	}
	if len(grp.kicked) != 1 || len(grp.revoked) != 1 {
		t.Fatalf("unblacklisted sender was affected: kicked=%v revoked=%v", grp.kicked, grp.revoked)
	}
}

func TestTwoLinksDoNotTriggerAutomaticBlacklist(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")
	groupJID := "1203630001@g.us"
	sender := "15550007777@s.whatsapp.net"
	if err := store.SetShield(ctx, groupJID, "anti_link", "1"); err != nil {
		t.Fatalf("enable anti-link: %v", err)
	}
	if err := store.SetShield(ctx, groupJID, "anti_link_mode", "delete"); err != nil {
		t.Fatalf("set anti-link delete mode: %v", err)
	}
	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    groupJID,
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: sender},
			},
		},
	}
	msg := command.Message{
		ID:              "two-links",
		Chat:            groupJID,
		Sender:          sender,
		Group:           true,
		Text:            "https://one.example https://two.example",
		GroupService:    grp,
		ModerationStore: store,
	}
	replyFn := func(context.Context, command.Reply) error { return nil }
	if _, err := moderateGroup(ctx, msg, replyFn); err != nil {
		t.Fatalf("moderateGroup: %v", err)
	}
	blacklisted, err := store.IsLinkBlacklisted(ctx, groupJID, []string{sender})
	if err != nil || blacklisted {
		t.Fatalf("two links triggered automatic blacklist: blacklisted=%v err=%v", blacklisted, err)
	}
	if len(grp.kicked) != 0 || len(grp.revoked) != 1 || grp.revoked[0] != msg.ID {
		t.Fatalf("two links should use regular anti-link delete mode, kicked=%v revoked=%v", grp.kicked, grp.revoked)
	}
}

func TestBlacklistedSenderIsNotKickedWithoutBotAdmin(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")
	groupJID := "1203630001@g.us"
	sender := "15550007777@s.whatsapp.net"
	if err := store.AddLinkBlacklist(ctx, groupJID, []string{sender}, "admin"); err != nil {
		t.Fatalf("AddLinkBlacklist: %v", err)
	}
	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID: groupJID,
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net"},
				{JID: sender},
			},
		},
	}
	var replyText string
	replyFn := func(_ context.Context, reply command.Reply) error {
		replyText = reply.Text
		return nil
	}
	msg := command.Message{
		ID:              "blacklisted-no-bot-admin",
		Chat:            groupJID,
		Sender:          sender,
		Group:           true,
		Text:            "https://one.example",
		GroupService:    grp,
		ModerationStore: store,
	}
	if _, err := moderateGroup(ctx, msg, replyFn); err != nil {
		t.Fatalf("moderateGroup: %v", err)
	}
	if len(grp.kicked) != 0 || len(grp.revoked) != 0 {
		t.Fatalf("message was moderated without bot admin permission: kicked=%v revoked=%v", grp.kicked, grp.revoked)
	}
	if !strings.Contains(replyText, "administrator") {
		t.Fatalf("expected bot administrator permission notice, got %q", replyText)
	}
}

func TestUnblacklistKickedMemberByValidatedPhoneNumber(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")
	groupJID := "1203630001@g.us"
	target := "15550007777@s.whatsapp.net"
	if err := store.AddLinkBlacklist(ctx, groupJID, []string{target, "alice-lid@lid"}, "auto"); err != nil {
		t.Fatalf("AddLinkBlacklist: %v", err)
	}
	adminMsg := command.Message{
		Chat:   groupJID,
		Sender: "15550008888@s.whatsapp.net",
		Group:  true,
		GroupService: &fakeModGroupService{info: command.GroupInfo{
			JID:    groupJID,
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550008888@s.whatsapp.net", IsAdmin: true},
			},
		}},
		ModerationStore: store,
	}
	var replyText string
	replyFn := func(_ context.Context, reply command.Reply) error {
		replyText = reply.Text
		return nil
	}
	if err := antiLinkCmd(ctx, adminMsg, []string{"unblacklist", "15550007777"}, replyFn); err != nil {
		t.Fatalf("antiLinkCmd unblacklist: %v", err)
	}
	blacklisted, err := store.IsLinkBlacklisted(ctx, groupJID, []string{target, "alice-lid@lid"})
	if err != nil || blacklisted {
		t.Fatalf("expected all aliases removed, got blacklisted=%v err=%v", blacklisted, err)
	}
	if !strings.Contains(replyText, "Removed") {
		t.Fatalf("expected successful removal reply, got %q", replyText)
	}
}

func TestNonAdminCannotUnblacklistMember(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.SetMode("public")
	groupJID := "1203630001@g.us"
	target := "15550007777@s.whatsapp.net"
	if err := store.AddLinkBlacklist(ctx, groupJID, []string{target}, "auto"); err != nil {
		t.Fatalf("AddLinkBlacklist: %v", err)
	}
	msg := command.Message{
		Chat:   groupJID,
		Sender: "15550006666@s.whatsapp.net",
		Group:  true,
		GroupService: &fakeModGroupService{info: command.GroupInfo{
			JID: groupJID,
			Participants: []command.GroupParticipant{
				{JID: "15550006666@s.whatsapp.net"},
				{JID: target},
			},
		}},
		ModerationStore: store,
	}
	replyText := ""
	replyFn := func(_ context.Context, reply command.Reply) error {
		replyText = reply.Text
		return nil
	}
	if err := antiLinkCmd(ctx, msg, []string{"unblacklist", "15550007777"}, replyFn); err != nil {
		t.Fatalf("antiLinkCmd: %v", err)
	}
	blacklisted, err := store.IsLinkBlacklisted(ctx, groupJID, []string{target})
	if err != nil || !blacklisted {
		t.Fatalf("non-admin cleared the blacklist: blacklisted=%v err=%v", blacklisted, err)
	}
	if !strings.Contains(replyText, "Only group admins") {
		t.Fatalf("expected admin denial, got %q", replyText)
	}
}

func TestToggleCommandAndInactiveMembers(t *testing.T) {
	t.Cleanup(owner.ResetForTest)
	store := openAccessTestStore(t)
	ctx := context.Background()
	owner.Set([]string{"15550009999"})
	owner.SetMode("public")

	grp := &fakeModGroupService{
		info: command.GroupInfo{
			JID:    "1203630002@g.us",
			BotJID: "15550000001@s.whatsapp.net",
			Participants: []command.GroupParticipant{
				{JID: "15550000001@s.whatsapp.net", IsAdmin: true},
				{JID: "15550008888@s.whatsapp.net", IsAdmin: true},
				{JID: "15550007777@s.whatsapp.net"},
			},
		},
	}

	var replies []string
	replyFn := func(_ context.Context, r command.Reply) error {
		if r.Text != "" {
			replies = append(replies, r.Text)
		}
		return nil
	}
	adminMsg := command.Message{
		Chat:            grp.info.JID,
		Sender:          "15550008888@s.whatsapp.net",
		Group:           true,
		GroupService:    grp,
		ModerationStore: store,
	}

	if err := toggleCommandCmd(ctx, adminMsg, []string{"ping", "off"}, replyFn); err != nil {
		t.Fatalf("toggleCommandCmd off: %v", err)
	}
	cfg, err := store.GetGroupConfig(ctx, grp.info.JID)
	if err != nil || len(cfg.DisabledCommands) != 1 || cfg.DisabledCommands[0] != "ping" {
		t.Fatalf("expected disabled_commands=[ping], got %+v err=%v", cfg.DisabledCommands, err)
	}

	// Verify command.NewProcessor blocks !ping in this group.
	reg, err := command.Default()
	if err != nil {
		t.Fatalf("command.Default: %v", err)
	}
	proc, err := command.NewProcessor(reg, memIdemp{}, "!", 5*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewProcessor: %v", err)
	}
	replies = nil
	if err := proc.Handle(ctx, command.Message{
		ID:              "msg-disabled-ping",
		Chat:            grp.info.JID,
		Sender:          "15550007777@s.whatsapp.net",
		Text:            "!ping",
		Group:           true,
		ModerationStore: store,
	}, replyFn); err != nil || len(replies) == 0 || !strings.Contains(replies[0], "disabled") {
		t.Fatalf("expected processor to block disabled !ping, err=%v replies=%v", err, replies)
	}

	// Verify !inactive filters out admins and kicks only stale non-admin members.
	inStore := &stubInactiveStore{
		ModerationStore: store,
		rows: []command.ActivityEntry{
			{UserJID: "15550008888@s.whatsapp.net", LastSeen: time.Now().Add(-40 * 24 * time.Hour).Unix(), Messages: 3}, // admin: must skip
			{UserJID: "15550007777@s.whatsapp.net", LastSeen: time.Now().Add(-40 * 24 * time.Hour).Unix(), Messages: 1}, // non-admin stale
		},
	}
	adminMsg.ModerationStore = inStore
	replies = nil
	if err := inactiveMembersCmd(ctx, adminMsg, []string{"30d", "kick"}, replyFn); err != nil {
		t.Fatalf("inactiveMembersCmd kick: %v", err)
	}
	if len(grp.kicked) != 1 || grp.kicked[0] != "15550007777@s.whatsapp.net" {
		t.Fatalf("expected only non-admin stale member kicked, got %v (replies=%v)", grp.kicked, replies)
	}
}
