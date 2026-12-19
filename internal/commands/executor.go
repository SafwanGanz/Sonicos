package command

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/owner"
)

// Idempotency is the deduplication contract used by the executor. It is a
// second layer beneath the durable queue.
type Idempotency interface {
	Begin(context.Context, string) (string, bool, error)
	Complete(context.Context, string, string) error
	Release(context.Context, string, string) error
	Close() error
}

// Processor routes an inbound message to a command or watcher with a bounded
// timeout and idempotency guarantees.
type Processor struct {
	registry    *Registry
	idempotency Idempotency
	mu          sync.RWMutex
	prefix      string
	prefixFn    func() string
	timeout     time.Duration
	logger      *slog.Logger
}

func NewProcessor(registry *Registry, idempotency Idempotency, prefix string, timeout time.Duration, logger *slog.Logger) (*Processor, error) {
	if registry == nil || idempotency == nil || logger == nil {
		return nil, fmt.Errorf("command registry, idempotency store, and logger are required")
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("command timeout must be positive")
	}
	return &Processor{
		registry:    registry,
		idempotency: idempotency,
		prefix:      prefix,
		timeout:     timeout,
		logger:      logger,
	}, nil
}

// SetPrefixFunc configures a dynamic prefix lookup function evaluated per incoming message.
func (p *Processor) SetPrefixFunc(fn func() string) {
	p.mu.Lock()
	p.prefixFn = fn
	p.mu.Unlock()
}

func (p *Processor) currentPrefix() string {
	p.mu.RLock()
	fn := p.prefixFn
	static := p.prefix
	p.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return static
}

func (p *Processor) Handle(parent context.Context, message Message, reply ReplyFunc) error {
	prefix := p.currentPrefix()
	text := strings.TrimSpace(message.Text)
	var isCommand bool
	if text != "" {
		if prefix != "" {
			isCommand = strings.HasPrefix(text, prefix)
		} else if name, _, parsed := ParseArgs(text, ""); parsed {
			_, isCommand = p.registry.Lookup(name)
		}
	}
	isAuthorized := owner.IsAuthorized(message.FromMe, message.Sender, message.SenderAlt)
	if owner.IsPrivate() && !isAuthorized {
		return nil
	}
	guard := p.registry.groupGuard()
	checkGroup := guard != nil && message.Group && !message.FromMe && !owner.IsPrivate()
	watchers := p.registry.Watchers()
	dmWatchers := p.registry.DMWatchers()
	shouldWatchGroup := !isCommand && message.Group && !message.FromMe && !owner.IsPrivate() && len(watchers) > 0
	shouldWatchDM := !isCommand && !message.Group && !message.FromMe && len(dmWatchers) > 0
	pollHandlers := p.registry.PollHandlers()
	isPollVote := message.PollVote != nil && len(pollHandlers) > 0
	interactionCandidate := message.PollVote != nil || (message.Group && message.QuotedMessageID != "" && text != "")
	if !interactionCandidate && !checkGroup && !isCommand && !shouldWatchGroup && !shouldWatchDM && !isPollVote {
		return nil
	}

	ctx, cancel := context.WithTimeout(parent, p.timeout)
	defer cancel()

	cfg, err := chatPolicy(ctx, message)
	if err != nil {
		return fmt.Errorf("load chat policy: %w", err)
	}
	if !isAuthorized && cfg.SudoOnly {
		return nil
	}

	key := message.Chat + ":" + message.ID
	token, claimed, err := p.idempotency.Begin(ctx, key)
	if err != nil {
		return fmt.Errorf("claim message processing: %w", err)
	}
	if !claimed {
		return nil
	}

	completed := false
	defer func() {
		if completed {
			return
		}
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer releaseCancel()
		if err := p.idempotency.Release(releaseCtx, key, token); err != nil {
			p.logger.Error("release message idempotency key failed", "message_id", message.ID, "error", err)
		}
	}()

	var dispatched, blocked bool
	if checkGroup && cfg.BotEnabled && cfg.ModerationEnabled {
		blocked, err = guard(ctx, message, reply)
		if err != nil {
			return fmt.Errorf("moderate group: %w", err)
		}
	}
	if !blocked && cfg.BotEnabled && interactionCandidate && !isCommand {
		resolved, ok, err := p.registry.resolveInteraction(ctx, message, prefix)
		if err != nil {
			return err
		}
		if ok {
			message = resolved
			isCommand = true
		}
	}
	switch {
	case blocked || (!cfg.BotEnabled && !isCommand):
	// Finish accounting without running commands, polls or passive watchers.
	case isCommand:
		if handled, gateErr := p.checkAndDispatchCommand(ctx, prefix, message, reply, cfg, &dispatched); gateErr != nil {
			return gateErr
		} else if handled {
			if err := p.idempotency.Complete(ctx, key, token); err != nil {
				return fmt.Errorf("complete message processing: %w", err)
			}
			completed = true
			return nil
		}
	case isPollVote:
		for _, h := range pollHandlers {
			if err := h(ctx, message, reply); err != nil {
				return fmt.Errorf("run poll handler: %w", err)
			}
		}
	default:
		activeWatchers := watchers
		if !message.Group {
			activeWatchers = dmWatchers
		}
		for _, w := range activeWatchers {
			if err := w(ctx, message, reply); err != nil {
				return fmt.Errorf("run message watcher: %w", err)
			}
		}
	}

	if err := p.idempotency.Complete(ctx, key, token); err != nil {
		return fmt.Errorf("complete message processing: %w", err)
	}
	completed = true
	if isCommand && dispatched {
		if fields := strings.Fields(strings.TrimPrefix(text, prefix)); len(fields) > 0 {
			p.logger.Info("command handled", "command", fields[0], "chat", message.Chat, "message_id", message.ID)
		}
	}
	return nil
}

func (p *Processor) checkAndDispatchCommand(ctx context.Context, prefix string, message Message, reply ReplyFunc, cfg GroupConfig, dispatched *bool) (bool, error) {
	name, _, parsed := ParseArgs(message.Text, prefix)
	var cmd Command
	var exists bool
	if parsed {
		cmd, exists = p.registry.Lookup(name)
	}

	isAuthorized := owner.IsAuthorized(message.FromMe, message.Sender, message.SenderAlt)
	if !cfg.BotEnabled {
		if !(exists && (cmd.Name == "bot" || cmd.Name == "botstatus") && isAuthorized) {
			return true, nil
		}
	}

	restrictionReply := cmd.StyleReply(reply)
	if exists {
		switch Permission(cmd.Permission) {
		case PermGroupAdmin:
			if !message.Group || (!isAuthorized && (message.GroupService == nil || !isGroupAdminUser(ctx, message))) {
				return true, restrictionReply(ctx, Reply{Text: "Only group admins can use this command in a group."})
			}
		case PermOwner:
			if !owner.IsController(message.FromMe, message.Sender, message.SenderAlt) {
				p.sendReaction(ctx, reply, "❌", cmd.Name, message.Chat)
				if err := restrictionReply(ctx, Reply{Text: "Only the bot owner can use this command."}); err != nil {
					return true, fmt.Errorf("reply owner-only restriction: %w", err)
				}
				return true, nil
			}
		case PermSudo:
			if !isAuthorized {
				p.sendReaction(ctx, reply, "❌", cmd.Name, message.Chat)
				if err := restrictionReply(ctx, Reply{Text: "Only the bot owner or sudo users can use this command."}); err != nil {
					return true, fmt.Errorf("reply sudo-only restriction: %w", err)
				}
				return true, nil
			}
		}
	}

	if exists && message.Group {
		normInput := normalize(name)
		if cmd.Name != "bot" && (slices.Contains(cfg.DisabledCommands, cmd.Name) || slices.Contains(cfg.DisabledCommands, normInput) || (message.InteractionOption != "" && slices.Contains(cfg.DisabledCommands, message.InteractionOption))) {
			p.sendReaction(ctx, reply, "❌", cmd.Name, message.Chat)
			if err := restrictionReply(ctx, Reply{Text: fmt.Sprintf("Command %s%s is disabled in this group.", prefix, cmd.Name)}); err != nil {
				return true, fmt.Errorf("reply disabled command: %w", err)
			}
			return true, nil
		}
		if cfg.AdminOnlyCommands && !isAuthorized {
			if message.GroupService == nil || !isGroupAdminUser(ctx, message) {
				p.sendReaction(ctx, reply, "❌", cmd.Name, message.Chat)
				if err := restrictionReply(ctx, Reply{Text: "Only group admins can use commands in this group."}); err != nil {
					return true, fmt.Errorf("reply admin-only restriction: %w", err)
				}
				return true, nil
			}
		}
	}

	var waitDone chan struct{}
	if exists {
		waitDone = make(chan struct{})
		go func(cmdName string) {
			defer close(waitDone)
			p.sendReaction(ctx, reply, "⏳", cmdName, message.Chat)
		}(cmd.Name)
	}

	ok, err := p.registry.Dispatch(ctx, prefix, message, reply)
	*dispatched = ok

	if waitDone != nil {
		<-waitDone
		finalEmoji := "👍"
		if err != nil {
			finalEmoji = "❌"
		}
		p.sendReaction(ctx, reply, finalEmoji, cmd.Name, message.Chat)
	}

	if err != nil {
		return false, fmt.Errorf("dispatch command: %w", err)
	}
	if !ok {
		p.logger.Warn("unknown bot command", "chat", message.Chat, "message_id", message.ID)
		if err := reply(ctx, Reply{Text: FormatReply("HELP", fmt.Sprintf("Error: Unknown command. Send %shelp to see available commands.", prefix))}); err != nil {
			return false, fmt.Errorf("reply to unknown command: %w", err)
		}
	}
	return false, nil
}

func (p *Processor) sendReaction(ctx context.Context, reply ReplyFunc, emoji, cmdName, chat string) {
	reactCtx, reactCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer reactCancel()
	if err := reply(reactCtx, Reply{Reaction: emoji}); err != nil {
		p.logger.Debug("command reaction failed", "reaction", emoji, "command", cmdName, "chat", chat, "error", err)
	}
}

// Apply the most restrictive settings across phone and alternate chat IDs.
func chatPolicy(ctx context.Context, msg Message) (GroupConfig, error) {
	cfg := GroupConfig{BotEnabled: true, ModerationEnabled: true}
	if msg.ModerationStore == nil {
		return cfg, nil
	}
	for i, chat := range []string{msg.Chat, msg.ChatAlt} {
		if chat == "" || (i == 1 && chat == msg.Chat) {
			continue
		}
		c, err := msg.ModerationStore.GetGroupConfig(ctx, chat)
		if err != nil {
			return GroupConfig{}, err
		}
		cfg.BotEnabled = cfg.BotEnabled && c.BotEnabled
		cfg.ModerationEnabled = cfg.ModerationEnabled && c.ModerationEnabled
		cfg.AdminOnlyCommands = cfg.AdminOnlyCommands || c.AdminOnlyCommands
		cfg.SudoOnly = cfg.SudoOnly || c.SudoOnly
		cfg.DisabledCommands = append(cfg.DisabledCommands, c.DisabledCommands...)
	}
	return cfg, nil
}

func isGroupAdminUser(ctx context.Context, msg Message) bool {
	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		return false
	}
	senderUser := stripUserPart(msg.Sender)
	senderAltUser := stripUserPart(msg.SenderAlt)
	for _, p := range info.Participants {
		if !p.IsAdmin && !p.IsSuperAdmin {
			continue
		}
		for _, candidate := range []string{senderUser, senderAltUser} {
			if candidate == "" {
				continue
			}
			if stripUserPart(p.JID) == candidate ||
				(p.LID != "" && stripUserPart(p.LID) == candidate) ||
				(p.PhoneNumber != "" && stripUserPart(p.PhoneNumber) == candidate) {
				return true
			}
		}
	}
	return false
}

func stripUserPart(jid string) string {
	jid = strings.TrimSpace(jid)
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	return jid
}
