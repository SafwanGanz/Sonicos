package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
	"github.com/SafwanGanz/Sonicos/internal/database"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/SafwanGanz/Sonicos/internal/functions/moderation"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	_ "github.com/SafwanGanz/Sonicos/internal/plugins"
	"github.com/SafwanGanz/Sonicos/internal/queue"
)

type CLIChatOptions struct {
	GroupMode bool
	Prefix    string
}

type cliGroupSvc struct {
	mu   sync.Mutex
	info command.GroupInfo
}

func (g *cliGroupSvc) GetInfo(_ context.Context, _ string) (command.GroupInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.info, nil
}

func (g *cliGroupSvc) ListJoined(_ context.Context) ([]command.GroupInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return []command.GroupInfo{g.info}, nil
}

func (g *cliGroupSvc) UpdateParticipants(_ context.Context, _ string, _ []string, _ command.ParticipantAction) error {
	return nil
}

func (g *cliGroupSvc) SetName(_ context.Context, _, name string) error {
	g.mu.Lock()
	g.info.Name = name
	g.mu.Unlock()
	return nil
}

func (g *cliGroupSvc) SetDescription(_ context.Context, _, description string) error {
	g.mu.Lock()
	g.info.Topic = description
	g.mu.Unlock()
	return nil
}

func (g *cliGroupSvc) SetPhoto(_ context.Context, _ string, _ []byte) error { return nil }
func (g *cliGroupSvc) SetAnnounce(_ context.Context, _ string, announce bool) error {
	g.mu.Lock()
	g.info.Announce = announce
	g.mu.Unlock()
	return nil
}
func (g *cliGroupSvc) SetLocked(_ context.Context, _ string, locked bool) error {
	g.mu.Lock()
	g.info.Locked = locked
	g.mu.Unlock()
	return nil
}
func (g *cliGroupSvc) SetJoinApproval(_ context.Context, _ string, requireApproval bool) error {
	g.mu.Lock()
	g.info.Approval = requireApproval
	g.mu.Unlock()
	return nil
}
func (g *cliGroupSvc) SetMemberAddMode(_ context.Context, _ string, allowAll bool) error {
	g.mu.Lock()
	g.info.MemberAddAll = allowAll
	g.mu.Unlock()
	return nil
}
func (g *cliGroupSvc) SetDisappearing(_ context.Context, _ string, seconds uint32) error {
	g.mu.Lock()
	g.info.EphemeralSec = seconds
	g.mu.Unlock()
	return nil
}
func (g *cliGroupSvc) GetInviteLink(_ context.Context, _ string, _ bool) (string, error) {
	return "https://chat.whatsapp.com/SONICOSCLISIM", nil
}
func (g *cliGroupSvc) GetJoinRequests(_ context.Context, _ string) ([]command.GroupRequest, error) {
	return nil, nil
}
func (g *cliGroupSvc) UpdateJoinRequests(_ context.Context, _ string, _ []string, _ bool) error {
	return nil
}
func (g *cliGroupSvc) RevokeMessage(_ context.Context, _, _, _ string) error { return nil }
func (g *cliGroupSvc) Leave(_ context.Context, _ string) error               { return nil }

type cliAccountSvc struct {
	mu       sync.Mutex
	settings map[string]string
}

func newCLIAccountSvc() *cliAccountSvc {
	return &cliAccountSvc{
		settings: map[string]string{
			"lastseen":     "contacts",
			"online":       "match_last_seen",
			"pp":           "contacts",
			"status":       "contacts",
			"groupadd":     "contacts",
			"calls":        "all",
			"readreceipts": "all",
		},
	}
}

func (a *cliAccountSvc) PinMessage(_ context.Context, _, _, _ string, _ bool, _ bool, _ uint32) error {
	return nil
}

func (a *cliAccountSvc) JoinGroupByLink(_ context.Context, codeOrURL string) (string, error) {
	return "120363000000000000@g.us (" + strings.TrimSpace(codeOrURL) + ")", nil
}

func (a *cliAccountSvc) SetSelfPhoto(_ context.Context, _ []byte) error { return nil }

func (a *cliAccountSvc) GetPrivacySettings(_ context.Context) (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]string, len(a.settings))
	for k, v := range a.settings {
		out[k] = v
	}
	return out, nil
}

func (a *cliAccountSvc) SetPrivacySetting(_ context.Context, setting, value string) (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(setting))
	a.settings[key] = strings.TrimSpace(value)
	out := make(map[string]string, len(a.settings))
	for k, v := range a.settings {
		out[k] = v
	}
	return out, nil
}

// RunCLIChat starts a local terminal REPL for testing commands and watchers
// offline without linking a live WhatsApp account.
func RunCLIChat(ctx context.Context, opts CLIChatOptions) error {
	cfg, err := config.Load()
	if err != nil {
		cfg = config.Config{Prefix: "!", BotMode: "public", CommandTimeout: 60 * time.Second}
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = cfg.Prefix
	}
	if prefix == "" {
		prefix = "!"
	}

	const cliUserJID = "15550000001@s.whatsapp.net"
	const cliGroupJID = "120363000000000001@g.us"

	owner.Set([]string{"15550000001"})
	owner.SetMode("public")
	command.SetCurrentPrefix(prefix)
	ai.Configure(cfg)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := command.Default()
	if err != nil {
		return err
	}

	db, err := database.Open(ctx, "sqlite3", "file::memory:?cache=shared")
	if err != nil {
		return fmt.Errorf("open in-memory sqlite: %w", err)
	}
	defer db.Close()

	modStore, err := moderation.NewSQLStore(ctx, db, "sqlite3")
	if err != nil {
		return fmt.Errorf("init moderation store: %w", err)
	}
	privacy.LoadFromStore(ctx, modStore)
	ai.LoadFromStore(ctx, modStore)

	processor, err := command.NewProcessor(registry, queue.NewMemory(), prefix, 60*time.Second, logger)
	if err != nil {
		return err
	}
	processor.SetPrefixFunc(command.CurrentPrefix)

	grpSvc := &cliGroupSvc{
		info: command.GroupInfo{
			JID:          cliGroupJID,
			Name:         "Sonicos Local Sandbox",
			Topic:        "Local CLI chat simulator",
			Owner:        cliUserJID,
			BotJID:       "15550009999@s.whatsapp.net",
			MemberAddAll: true,
			Participants: []command.GroupParticipant{
				{JID: cliUserJID, PhoneNumber: cliUserJID, IsAdmin: true, IsSuperAdmin: true},
				{JID: "15550009999@s.whatsapp.net", PhoneNumber: "15550009999@s.whatsapp.net", IsAdmin: true},
				{JID: "15550000002@s.whatsapp.net", PhoneNumber: "15550000002@s.whatsapp.net"},
			},
		},
	}
	acctSvc := newCLIAccountSvc()

	fmt.Printf("Sonicos CLI Simulator (prefix=%q, group=%v). Type %shelp or /quit.\n", prefix, opts.GroupMode, prefix)
	scanner := bufio.NewScanner(os.Stdin)
	var seq atomic.Int64

	for {
		fmt.Print("you> ")
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line == "/quit" || line == "exit" || line == "quit" {
			break
		}

		chatJID := cliUserJID
		if opts.GroupMode {
			chatJID = cliGroupJID
		}
		msgID := fmt.Sprintf("cli-%d", seq.Add(1))
		msg := command.Message{
			SupportsMessageEdits: true,
			ID:                   msgID,
			Chat:                 chatJID,
			Sender:               cliUserJID,
			SenderAlt:            cliUserJID,
			SenderName:           "CLI Tester",
			Text:                 line,
			Group:                opts.GroupMode,
			Timestamp:            time.Now(),
			GroupService:         grpSvc,
			AccountService:       acctSvc,
			ModerationStore:      modStore,
		}

		replyFn := func(_ context.Context, r command.Reply) error {
			if r.Reaction != "" {
				return nil
			}
			switch {
			case r.Status != nil:
				if r.Status.OnSent != nil {
					r.Status.OnSent(msgID + "-status")
				}
				fmt.Printf("bot> [Status] %s\n", r.Status.Text)
			case r.Album != nil:
				for _, item := range r.Album.Items {
					fmt.Printf("bot> [Album image] %s\n", item.Caption)
				}
			case r.Text != "":
				fmt.Printf("bot> %s\n", r.Text)
				if r.OnTextSent != nil {
					return r.OnTextSent(msgID + "-reply")
				}
			case r.Image != nil:
				fmt.Printf("bot> [Image %dx%d %s, %d bytes] %s\n", r.Image.Width, r.Image.Height, r.Image.MIMEType, len(r.Image.Data), r.Image.Caption)
			case r.Poll != nil:
				fmt.Printf("bot> [Poll: %s] Options: %s\n", r.Poll.Name, strings.Join(r.Poll.Options, " | "))
			case r.Document != nil:
				fmt.Printf("bot> [Document: %s (%s), %d bytes] %s\n", r.Document.FileName, r.Document.MIMEType, len(r.Document.Data), r.Document.Caption)
			case r.Audio != nil:
				fmt.Printf("bot> [Audio %s, %ds, %d bytes]\n", r.Audio.MIMEType, r.Audio.Seconds, len(r.Audio.Data))
			case r.Video != nil:
				fmt.Printf("bot> [Video %dx%d, %d bytes] %s\n", r.Video.Width, r.Video.Height, len(r.Video.Data), r.Video.Caption)
			case r.Sticker != nil:
				fmt.Printf("bot> [Sticker %d bytes, animated=%v, sound=%v]\n", len(r.Sticker.Data), r.Sticker.Animated, r.Sticker.Audio)
			}
			return nil
		}

		if err := processor.Handle(ctx, msg, replyFn); err != nil {
			fmt.Printf("err> %v\n", err)
		}
	}
	return scanner.Err()
}
