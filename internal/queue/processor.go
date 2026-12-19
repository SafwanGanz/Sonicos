package queue

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"sync"
	"time"

	"github.com/polymorfa/hypermeow/types/events"
)

// Handler processes a single reconstructed inbound message.
type Handler func(context.Context, *events.Message) error

// laneCount bounds the per-chat serialization table. Jobs for the same chat are
// processed one at a time (preserving order and preventing concurrent duplicate
// processing), while different chats run concurrently across lanes.
const laneCount = 256

// Processor wraps a Queue with claim/complete/fail accounting and per-chat
// serialization.
type Processor struct {
	q       *Queue
	handler Handler
	logger  *slog.Logger
	lanes   [laneCount]sync.Mutex
}

// NewProcessor builds a Processor. handler must be non-nil.
func NewProcessor(q *Queue, handler Handler, logger *slog.Logger) *Processor {
	if logger == nil {
		logger = slog.Default()
	}
	return &Processor{q: q, handler: handler, logger: logger}
}

func (p *Processor) laneFor(chatJID string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(chatJID))
	return &p.lanes[h.Sum32()%laneCount]
}

// Process claims and processes one message (live/fallback path). It returns nil
// when the job was not claimable (duplicate/already in flight).
func (p *Processor) Process(ctx context.Context, evt *events.Message) error {
	chatJID := evt.Info.Chat.String()
	messageID := string(evt.Info.ID)

	lane := p.laneFor(chatJID)
	lane.Lock()

	claimCtx, claimCancel := context.WithTimeout(ctx, 5*time.Second)
	attempts, claimed, err := p.q.Claim(claimCtx, chatJID, messageID)
	claimCancel()
	if err != nil || !claimed {
		lane.Unlock()
		return err
	}
	return p.runLocked(ctx, lane, chatJID, messageID, evt, attempts)
}

// ProcessPreClaimed processes an inbound message that was already inserted and
// claimed in one round-trip by EnqueueAndClaim.
func (p *Processor) ProcessPreClaimed(ctx context.Context, evt *events.Message, attempts int) error {
	if attempts <= 0 {
		attempts = 1
	}
	chatJID := evt.Info.Chat.String()
	messageID := string(evt.Info.ID)

	lane := p.laneFor(chatJID)
	lane.Lock()
	return p.runLocked(ctx, lane, chatJID, messageID, evt, attempts)
}

// ProcessClaimed processes a job that has already been claimed (recovery path).
func (p *Processor) ProcessClaimed(ctx context.Context, job Job) error {
	evt, err := p.q.EventFromJob(job)
	if err != nil {
		return errors.Join(err, p.q.Fail(ctx, job.ChatJID, job.MessageID, job.Attempts, job.MaxAttempts, err))
	}
	lane := p.laneFor(job.ChatJID)
	lane.Lock()
	return p.runLocked(ctx, lane, job.ChatJID, job.MessageID, evt, job.Attempts)
}

// runLocked executes the handler under lane (unlocking lane as soon as handler
// completes) and then records success or bounded retry in the database.
func (p *Processor) runLocked(ctx context.Context, lane *sync.Mutex, chatJID, messageID string, evt *events.Message, attempts int) error {
	// Waiting in the channel or for a chat lane may have outlasted our claim.
	owned, err := p.q.refresh(ctx, chatJID, messageID, attempts)
	if err != nil || !owned {
		lane.Unlock()
		return err
	}
	completed := false
	var processErr error
	defer func() {
		if completed {
			return
		}
		failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := p.q.Fail(failCtx, chatJID, messageID, attempts, DefaultMaxAttempts, processErr); err != nil {
			p.logger.Error("record message job failure failed", "chat", chatJID, "message_id", messageID, "error", err)
		}
	}()

	func() {
		defer lane.Unlock()
		processErr = p.handler(ctx, evt)
	}()
	if processErr != nil {
		return processErr
	}
	completeCtx, completeCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	err = p.q.Complete(completeCtx, chatJID, messageID, attempts)
	completeCancel()
	if err != nil {
		return err
	}
	completed = true
	return nil
}
