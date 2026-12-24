package whatsapp

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/dispatcher"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcome"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/queue"
	"github.com/SafwanGanz/Sonicos/internal/workers"
	"github.com/polymorfa/hypermeow"
	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/proto/waWa6"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/store/sqlstore"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	waLog "github.com/polymorfa/hypermeow/util/log"
	"github.com/purpshell/meowcaller"
	"github.com/purpshell/meowcaller/signaling"
	"github.com/rs/zerolog"
)

const (
	incomingSkewTolerance    = 15 * time.Second
	offlineSyncMaxAge        = 30 * time.Second
	placeholderCommandMaxAge = 2 * time.Minute
)

type Bot struct {
	client     *whatsmeow.Client
	callClient *meowcaller.Client
	processor  *command.Processor
	sender     *dispatcher.Sender
	moderation command.ModerationStore
	groups     *groupService
	accountSvc command.AccountService
	audioCache *stickerAudioCache
	voCache    *viewOnceCache
	fastStore  *fastDeviceContainer
	workers    int
	queue      chan *events.Message
	jobs       *queue.Queue
	jobProc    *queue.Processor
	logger     *slog.Logger
	statusCh   chan *events.Message
	privacySem chan struct{}

	autoApproveRequests bool
	blockedNumbers      []string

	sessionOpMu sync.Mutex
	pairMu      sync.RWMutex
	runCtx      context.Context
	qrCancel    context.CancelFunc
	qrSnap      QRSnapshot
	qrReady     chan struct{}
	connectedAt time.Time

	syncMu                   sync.RWMutex
	acceptAfter              time.Time
	offlineSyncing           bool
	offlineSyncStartedAt     time.Time
	offlineMessagesRemaining int
	awaitingConnect          bool
	now                      func() time.Time
	warmingUp                atomic.Bool
	started                  atomic.Bool
	reloginPending           atomic.Bool

	listenerMu sync.RWMutex
	listener   EventListener

	callReplyMu sync.Mutex
	callReplies map[string]time.Time

	welcomeService *welcome.Service
}

func (b *Bot) shouldSendCallReply(callerKey string) bool {
	if b == nil || callerKey == "" {
		return false
	}
	now := b.currentTime()
	b.callReplyMu.Lock()
	defer b.callReplyMu.Unlock()
	if b.callReplies == nil {
		b.callReplies = make(map[string]time.Time)
	}
	for k, exp := range b.callReplies {
		if now.After(exp) {
			delete(b.callReplies, k)
		}
	}
	if exp, ok := b.callReplies[callerKey]; ok && now.Before(exp) {
		return false
	}
	b.callReplies[callerKey] = now.Add(5 * time.Minute)
	return true
}

// CallClient returns the meowcaller engine used for group audio streaming.
func (b *Bot) CallClient() *meowcaller.Client { return b.callClient }

// UnmuteCall tells WhatsApp that this client is unmuted in an active group call.
func (b *Bot) UnmuteCall(ctx context.Context, callID string, creator types.JID) error {
	if b == nil || b.client == nil {
		return fmt.Errorf("WhatsApp client unavailable")
	}
	internals := b.client.DangerousInternals()
	node, err := buildCallUnmuteNode(callID, creator, internals.GenerateRequestID())
	if err != nil {
		return err
	}
	if err := internals.SendNode(ctx, node); err != nil {
		return fmt.Errorf("send group-call unmute signal: %w", err)
	}
	return nil
}

func buildCallUnmuteNode(callID string, creator types.JID, requestID string) (waBinary.Node, error) {
	if callID == "" || creator.IsEmpty() || requestID == "" {
		return waBinary.Node{}, fmt.Errorf("call ID, creator, and request ID are required to unmute")
	}
	node := signaling.BuildMuteV2(callID, types.NewJID(callID, "call"), creator, "0")
	node.Attrs["id"] = requestID
	return node, nil
}

// WelcomeService returns the welcome/profile lookup service if initialized.
func (b *Bot) WelcomeService() *welcome.Service {
	if b == nil {
		return nil
	}
	return b.welcomeService
}

func (b *Bot) SetModerationStore(store command.ModerationStore) {
	b.moderation = store
	if settingsStore, ok := store.(welcome.SettingsStore); ok {
		b.welcomeService = welcome.NewService(b.client, settingsStore, b.logger)
	}
}

func whatsmeowCallLogger(_ *slog.Logger) zerolog.Logger {
	zl := zerolog.New(os.Stdout).With().Timestamp().Logger()
	return zl.Level(zerolog.WarnLevel)
}

func (b *Bot) SetMessageQueue(q *queue.Queue) {
	b.jobs = q
	if q != nil {
		b.jobProc = queue.NewProcessor(q, b.processMessage, b.logger)
	}
}

func (b *Bot) EnableFastStore(ctx context.Context, db *sql.DB) {
	if b == nil || b.client == nil || b.client.Store == nil || db == nil {
		return
	}
	b.fastStore = attachFastStore(ctx, b.client.Store, db, b.logger)
}

func (b *Bot) FlushStore(ctx context.Context) error {
	if b == nil || b.fastStore == nil {
		return nil
	}
	return b.fastStore.Flush(ctx)
}

func (b *Bot) SetEventListener(fn EventListener) {
	b.listenerMu.Lock()
	b.listener = fn
	b.listenerMu.Unlock()
}

func (b *Bot) emitEvent(event string, data any) {
	b.listenerMu.RLock()
	fn := b.listener
	b.listenerMu.RUnlock()
	if fn != nil {
		fn(event, data)
	}
}

func (b *Bot) baseCtx() context.Context {
	b.pairMu.RLock()
	ctx := b.runCtx
	b.pairMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (b *Bot) currentTime() time.Time {
	if b != nil && b.now != nil {
		return b.now().UTC()
	}
	return time.Now().UTC()
}

func (b *Bot) markConnecting() {
	now := b.currentTime()
	b.syncMu.Lock()
	b.acceptAfter = now
	b.offlineSyncing = false
	b.offlineMessagesRemaining = 0
	b.awaitingConnect = true
	b.syncMu.Unlock()
}

func (b *Bot) markConnected() {
	now := b.currentTime()
	b.syncMu.Lock()
	if b.awaitingConnect {
		if now.After(b.acceptAfter) {
			b.acceptAfter = now
		}
		b.awaitingConnect = false
	}
	b.syncMu.Unlock()
}

func (b *Bot) markDisconnected() {
	b.syncMu.Lock()
	b.offlineSyncing = false
	b.offlineMessagesRemaining = 0
	b.awaitingConnect = true
	b.syncMu.Unlock()
}

func (b *Bot) markOfflineSyncStarted(messages int) {
	if messages <= 0 {
		return
	}
	now := b.currentTime()
	b.syncMu.Lock()
	b.offlineSyncing = true
	b.offlineSyncStartedAt = now
	b.offlineMessagesRemaining = messages
	if b.awaitingConnect && now.After(b.acceptAfter) {
		b.acceptAfter = now
	}
	b.syncMu.Unlock()
}

func (b *Bot) markOfflineSyncCompleted() {
	b.syncMu.Lock()
	b.offlineSyncing = false
	b.offlineSyncStartedAt = time.Time{}
	b.offlineMessagesRemaining = 0
	b.syncMu.Unlock()
}

func (b *Bot) isMessageWithinLiveWindow(evt *events.Message) bool {
	if evt == nil || evt.Info.Timestamp.IsZero() {
		return true
	}
	b.syncMu.RLock()
	acceptAfter := b.acceptAfter
	b.syncMu.RUnlock()
	if acceptAfter.IsZero() {
		return true
	}
	earliestAccepted := acceptAfter.Truncate(time.Second).Add(-incomingSkewTolerance)
	return !evt.Info.Timestamp.UTC().Before(earliestAccepted)
}

func (b *Bot) shouldIgnoreIncomingMessage(evt *events.Message) (string, bool) {
	if ShouldIgnoreMessage(evt) {
		return "ignored_event", true
	}
	_, _, isRevoke := isRevokeProtocolMessage(evt)
	_, _, _, isEdit := isEditProtocolMessage(evt)
	if evt.Message != nil && !isRevoke && !isEdit && isNonActionableProtocolEvent(evt) {
		return "ignored_event", true
	}

	now := b.currentTime()

	b.syncMu.Lock()
	if b.offlineSyncing && !b.offlineSyncStartedAt.IsZero() && now.Sub(b.offlineSyncStartedAt) > offlineSyncMaxAge {
		b.offlineSyncing = false
		b.offlineSyncStartedAt = time.Time{}
		b.offlineMessagesRemaining = 0
	}
	offlineSyncing := b.offlineSyncing
	awaitingConnect := b.awaitingConnect
	acceptAfter := b.acceptAfter
	if offlineSyncing {
		isClearlyLive := !evt.Info.Timestamp.IsZero() &&
			!acceptAfter.IsZero() &&
			evt.Info.Timestamp.UTC().After(acceptAfter.Truncate(time.Second).Add(incomingSkewTolerance))
		if !isClearlyLive {
			if b.offlineMessagesRemaining > 0 {
				b.offlineMessagesRemaining--
				if b.offlineMessagesRemaining == 0 {
					b.offlineSyncing = false
					b.offlineSyncStartedAt = time.Time{}
				}
			}
			b.syncMu.Unlock()
			return "offline_sync", true
		}
	}
	b.syncMu.Unlock()

	cutoff := acceptAfter
	if awaitingConnect {
		if now.After(cutoff) {
			cutoff = now
		}
	}

	if !cutoff.IsZero() && !evt.Info.Timestamp.IsZero() {
		earliestAccepted := cutoff.Truncate(time.Second).Add(-incomingSkewTolerance)
		if evt.Info.Timestamp.UTC().Before(earliestAccepted) {
			return "before_connect", true
		}
	}

	return "", false
}

func (b *Bot) shouldIgnoreGroupChange(evt *events.GroupInfo) (string, bool) {
	if evt == nil || (len(evt.Join) == 0 && len(evt.Leave) == 0) {
		return "empty_change", true
	}
	now := b.currentTime()

	b.syncMu.Lock()
	if b.offlineSyncing && !b.offlineSyncStartedAt.IsZero() && now.Sub(b.offlineSyncStartedAt) > offlineSyncMaxAge {
		b.offlineSyncing = false
		b.offlineSyncStartedAt = time.Time{}
		b.offlineMessagesRemaining = 0
	}
	offlineSyncing := b.offlineSyncing
	awaitingConnect := b.awaitingConnect
	acceptAfter := b.acceptAfter
	b.syncMu.Unlock()

	const joinSkewTolerance = 30 * time.Second
	if offlineSyncing {
		isClearlyLive := !evt.Timestamp.IsZero() &&
			!acceptAfter.IsZero() &&
			evt.Timestamp.UTC().After(acceptAfter.Truncate(time.Second).Add(incomingSkewTolerance))
		if !isClearlyLive {
			return "offline_sync", true
		}
	}

	cutoff := acceptAfter
	if awaitingConnect && now.After(cutoff) {
		cutoff = now
	}
	if !cutoff.IsZero() && !evt.Timestamp.IsZero() {
		earliestAccepted := cutoff.Truncate(time.Second).Add(-joinSkewTolerance)
		if evt.Timestamp.UTC().Before(earliestAccepted) {
			return "before_connect", true
		}
	}
	return "", false
}

func (b *Bot) warmGroupCache(ctx context.Context) {
	if b.client == nil || b.client.Store == nil || b.client.Store.ID == nil {
		return
	}
	if !b.warmingUp.CompareAndSwap(false, true) {
		return
	}
	defer b.warmingUp.Store(false)

	warmCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	joined, err := b.client.GetJoinedGroups(warmCtx)
	if err != nil {
		if b.logger != nil {
			b.logger.Debug("group cache pre-warm skipped", "error", err)
		}
		return
	}
	if b.groups != nil {
		for _, g := range joined {
			b.groups.Prime(g)
		}
	}
}

func loginClientPayload(device *store.Device) *waWa6.ClientPayload {
	if device == nil {
		return nil
	}
	payload := device.GetClientPayload()
	if payload == nil || device.ID == nil {
		return payload
	}
	// Present logged-in companion sessions with Android UserAgent and no WebInfo
	// so WhatsApp delivers view-once media payloads instead of withholding them
	// as <unavailable type="view_once"/>. Registration (device.ID == nil) stays
	// on the default WEB payload so QR and pairing-code linking remain accepted.
	if payload.UserAgent == nil {
		payload.UserAgent = &waWa6.ClientPayload_UserAgent{}
	}
	payload.UserAgent.Platform = waWa6.ClientPayload_UserAgent_ANDROID.Enum()
	payload.WebInfo = nil
	return payload
}

func NewBot(store *sqlstore.Container, processor *command.Processor, workers, queueSize int, logger *slog.Logger, autoApproveRequests bool, blockedNumbers []string) (*Bot, error) {
	device, err := store.GetFirstDevice(context.Background())
	if err != nil {
		return nil, fmt.Errorf("load WhatsApp device: %w", err)
	}

	client := whatsmeow.NewClient(device, waLog.Stdout("whatsmeow", "WARN", false))
	client.EnableAutoReconnect = true
	client.InitialAutoReconnect = true
	client.GetClientPayload = func() *waWa6.ClientPayload {
		return loginClientPayload(device)
	}

	// meowcaller must wrap the client before it connects so call event handlers
	// are installed before the receive loop starts.
	callOptions := []meowcaller.Option{meowcaller.WithLogger(whatsmeowCallLogger(logger))}
	callClient := meowcaller.NewClient(client, callOptions...)

	now := time.Now().UTC()
	sendFn := func(ctx context.Context, chat types.JID, msg *waE2E.Message) (*whatsmeow.SendResponse, error) {
		from := "bot"
		if device.ID != nil {
			from = device.ID.ToNonAD().String()
		}
		kind, preview := messageLogSummary(msg)
		resp, err := client.SendMessage(ctx, chat, msg)
		if err != nil {
			if logger != nil {
				logger.Error("❌ message send failed",
					"from", from,
					"to", chat.ToNonAD().String(),
					"type", kind,
					"text", preview,
					"reason", err,
				)
			}
			return nil, err
		}
		if logger != nil {
			logger.Info("📤 outgoing message",
				"from", from,
				"to", chat.ToNonAD().String(),
				"type", kind,
				"text", preview,
			)
		}
		return &resp, nil
	}
	groupsSvc := newGroupServiceCache(client)
	bot := &Bot{
		client:              client,
		callClient:          callClient,
		processor:           processor,
		sender:              dispatcher.New(sendFn, StripQuotedContext, dispatcher.DefaultFallbackTimeout),
		groups:              groupsSvc,
		accountSvc:          newAccountService(client, groupsSvc),
		audioCache:          newStickerAudioCache(),
		voCache:             newViewOnceCache(),
		workers:             workers,
		queue:               make(chan *events.Message, queueSize),
		statusCh:            make(chan *events.Message, 64),
		privacySem:          make(chan struct{}, 8),
		logger:              logger,
		autoApproveRequests: autoApproveRequests,
		blockedNumbers:      blockedNumbers,
		qrSnap:              QRSnapshot{State: "disconnected"},
		acceptAfter:         now,
		awaitingConnect:     true,
		now:                 time.Now,
	}

	return bot, nil
}

func (b *Bot) Run(ctx context.Context) error {
	if !b.started.CompareAndSwap(false, true) {
		return fmt.Errorf("bot already started")
	}
	b.pairMu.Lock()
	b.runCtx = ctx
	b.pairMu.Unlock()

	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	pool := workers.New(b.workers)
	defer func() {
		cancel()
		pool.Wait()
	}()
	pool.Start(workerCtx, (&workers.Worker[*events.Message]{
		Queue:  b.queue,
		Handle: b.processJob,
	}).Run)

	if b.autoApproveRequests && len(b.blockedNumbers) > 0 {
		pool.Go(workerCtx, (&workers.Scheduler{Interval: 30 * time.Second, Task: b.autoApproveOnce}).Run)
	}

	if b.jobs != nil {
		pool.Go(workerCtx, (&workers.Scheduler{Interval: queue.PollEvery, Task: b.sweepOnce}).Run)
	}

	if b.moderation != nil {
		pool.Go(workerCtx, (&workers.Scheduler{Interval: 15 * time.Second, Task: b.dispatchDueReminders}).Run)
	}
	pool.Go(workerCtx, b.runStatusWorker)

	b.client.AddEventHandler(b.handleEvent(workerCtx))

	if b.client.Store.ID == nil {
		if err := b.startPairingSession(ctx); err != nil {
			return fmt.Errorf("prepare WhatsApp pairing: %w", err)
		}
	} else {
		b.markConnecting()
		if err := b.client.ConnectContext(ctx); err != nil {
			return fmt.Errorf("connect to WhatsApp: %w", err)
		}
	}

	<-ctx.Done()
	b.cancelPairingSession()
	b.client.Disconnect()
	if b.fastStore != nil {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 10*time.Second)
		b.fastStore.Close(flushCtx)
		flushCancel()
	}
	return nil
}

func (b *Bot) handleEvent(ctx context.Context) whatsmeow.EventHandler {
	return func(raw any) {
		switch evt := raw.(type) {
		case *events.Message:
			if evt != nil && evt.Info.Chat == types.StatusBroadcastJID {
				b.enqueueStatusBroadcast(evt)
				return
			}
			if evt != nil && evt.UnavailableRequestID != "" && !evt.Info.Chat.IsBroadcastList() {
				b.handlePlaceholderResend(ctx, evt)
				return
			}
			if reason, ignore := b.shouldIgnoreIncomingMessage(evt); ignore {
				if reason != "ignored_event" {
					b.rememberViewOnce(ctx, evt)
				}
				if evt != nil && b.logger != nil {
					b.logger.Debug("ignoring incoming WhatsApp message",
						"reason", reason,
						"chat", evt.Info.Chat.String(),
						"message_id", evt.Info.ID,
						"timestamp", evt.Info.Timestamp.UTC(),
					)
				}
				return
			}
			if isNonActionableProtocolEvent(evt) {
				return
			}
			if targetChat, targetMsgID, isRevoke := isRevokeProtocolMessage(evt); isRevoke {
				go b.handleIncomingRevoke(ctx, evt, targetChat, targetMsgID)
				return
			}
			if targetChat, targetMsgID, newText, isEdit := isEditProtocolMessage(evt); isEdit {
				go b.handleIncomingEdit(ctx, evt, targetChat, targetMsgID, newText)
				return
			}
			if b.logger != nil {
				kind, preview := messageLogSummary(evt.Message)
				b.logger.Info("📩 incoming message",
					"from", evt.Info.Sender.ToNonAD().String(),
					"to", evt.Info.Chat.ToNonAD().String(),
					"type", kind,
					"text", preview,
					"message_id", string(evt.Info.ID),
				)
			}
			b.rememberViewOnce(ctx, evt)
			b.observeMessageForPrivacy(ctx, evt)
			if b.enforceRestrictedMessage(ctx, evt) {
				return
			}
			b.deliverMessage(ctx, evt)
		case *events.CallOffer:
			if evt != nil {
				go b.handleIncomingCallOffer(ctx, evt)
			}
		case *events.CallOfferNotice:
			if evt != nil && b.logger != nil {
				b.logger.Info("📞 incoming group call",
					"from", callLogFrom(evt.BasicCallMeta),
					"to", callLogTo(b, evt.BasicCallMeta),
					"call_id", evt.CallID,
					"media", evt.Media,
					"type", evt.Type,
				)
			}
		case *events.CallAccept:
			if evt != nil && b.logger != nil {
				b.logger.Info("📞 call accepted",
					"from", callLogFrom(evt.BasicCallMeta),
					"to", callLogTo(b, evt.BasicCallMeta),
					"call_id", evt.CallID,
				)
			}
		case *events.CallReject:
			if evt != nil && b.logger != nil {
				b.logger.Info("📵 call rejected",
					"from", callLogFrom(evt.BasicCallMeta),
					"to", callLogTo(b, evt.BasicCallMeta),
					"call_id", evt.CallID,
				)
			}
		case *events.CallTerminate:
			if evt != nil && b.logger != nil {
				b.logger.Info("📴 call ended",
					"from", callLogFrom(evt.BasicCallMeta),
					"to", callLogTo(b, evt.BasicCallMeta),
					"call_id", evt.CallID,
					"reason", evt.Reason,
				)
			}
		case *events.UndecryptableMessage:
			b.handleUndecryptableMessage(ctx, evt)
		case *events.OfflineSyncPreview:
			if evt == nil {
				return
			}
			if b.logger != nil {
				b.logger.Info("WhatsApp offline sync started", "total", evt.Total, "messages", evt.Messages)
			}
			b.markOfflineSyncStarted(evt.Messages)
		case *events.OfflineSyncCompleted:
			if evt == nil {
				return
			}
			if b.logger != nil {
				b.logger.Info("WhatsApp offline sync completed", "count", evt.Count)
			}
			b.markOfflineSyncCompleted()
		case *events.GroupInfo:
			if evt != nil && b.groups != nil {
				b.groups.Invalidate(evt.JID.String())
			}
			if evt != nil && len(evt.Join) > 0 && b.moderation != nil && b.groups != nil {
				go func(groupEvt *events.GroupInfo) {
					wctx, cancel := context.WithTimeout(ctx, 45*time.Second)
					defer cancel()
					if err := enforceLinkBlacklistJoiners(
						wctx,
						groupEvt.JID.ToNonAD().String(),
						groupJoinerJIDs(groupEvt),
						b.moderation,
						b.groups,
						b.logger,
						b.botJIDs(),
					); err != nil && b.logger != nil {
						b.logger.Error("enforce link blacklist on group join", "group", groupEvt.JID.String(), "error", err)
					}
				}(evt)
			}
			if evt != nil && (len(evt.Join) > 0 || len(evt.Leave) > 0 || len(evt.Promote) > 0 || len(evt.Demote) > 0) && b.welcomeService != nil {
				if reason, ignore := b.shouldIgnoreGroupChange(evt); ignore {
					if b.logger != nil {
						b.logger.Debug("ignoring group change event", "group", evt.JID.String(), "reason", reason)
					}
					return
				}
				go func(groupEvt *events.GroupInfo) {
					wctx, cancel := context.WithTimeout(ctx, 45*time.Second)
					defer cancel()
					if err := b.welcomeService.HandleGroupInfo(wctx, groupEvt); err != nil && b.logger != nil {
						b.logger.Error("handle group change", "group", groupEvt.JID.String(), "error", err)
					}
				}(evt)
			}
		case *events.Connected:
			if b.logger != nil {
				b.logger.Info("WhatsApp connected")
			}
			b.markConnected()
			connectedAt := b.currentTime()
			b.pairMu.Lock()
			b.connectedAt = connectedAt
			b.qrSnap = QRSnapshot{State: "connected"}
			b.pairMu.Unlock()
			b.emitEvent("status", map[string]any{"event": "connected"})
			go b.warmGroupCache(ctx)
		case *events.Disconnected:
			if b.logger != nil {
				b.logger.Warn("WhatsApp disconnected")
			}
			b.markDisconnected()
			b.pairMu.Lock()
			b.connectedAt = time.Time{}
			if b.client != nil && b.client.Store != nil && b.client.Store.ID != nil {
				b.qrSnap = QRSnapshot{State: "disconnected"}
			}
			b.pairMu.Unlock()
			b.emitEvent("status", map[string]any{"event": "disconnected"})
		case *events.LoggedOut:
			reason := ""
			if evt != nil {
				reason = evt.Reason.String()
			}
			if b.logger != nil {
				b.logger.Error("WhatsApp session logged out", "reason", reason)
			}
			b.markDisconnected()
			b.pairMu.Lock()
			b.connectedAt = time.Time{}
			b.qrSnap = QRSnapshot{State: "disconnected"}
			b.pairMu.Unlock()
			b.emitEvent("status", map[string]any{"event": "logged_out", "reason": reason})
			if ctx.Err() == nil && b.reloginPending.CompareAndSwap(false, true) {
				go func() {
					defer b.reloginPending.Store(false)
					if err := b.startPairingSession(b.baseCtx()); err != nil && b.logger != nil {
						b.logger.Warn("failed to restart pairing session after logout", "error", err)
					}
				}()
			}
		}
	}
}

// deliverMessage persists an accepted inbound message to the durable queue and,
// when possible, hands it straight to a worker via the in-memory channel. When
// no durable queue is configured it falls back to a best-effort channel send.
func (b *Bot) deliverMessage(ctx context.Context, evt *events.Message) {
	if b.jobs == nil {
		select {
		case b.queue <- evt:
		case <-ctx.Done():
		default:
			if b.logger != nil {
				b.logger.Warn("message queue full; dropping incoming message", "chat", evt.Info.Chat.String(), "message_id", evt.Info.ID)
			}
		}
		return
	}

	inserted, err := b.jobs.EnqueueAndClaim(ctx, evt)
	if err != nil {
		b.logger.Error("❌ persist incoming message failed",
			"from", evt.Info.Sender.ToNonAD().String(),
			"to", evt.Info.Chat.ToNonAD().String(),
			"message_id", evt.Info.ID,
			"reason", err,
		)
		return
	}

	if !inserted {
		return
	}

	select {
	case b.queue <- evt:
	case <-ctx.Done():
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if relErr := b.jobs.ReleaseToPending(relCtx, evt.Info.Chat.String(), string(evt.Info.ID)); relErr != nil && b.logger != nil {
			b.logger.Warn("release unqueued message job failed", "chat", evt.Info.Chat.String(), "message_id", evt.Info.ID, "error", relErr)
		}
		relCancel()
	default:
		// Revert to pending so the recovery sweeper can pick it up immediately.
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if relErr := b.jobs.ReleaseToPending(relCtx, evt.Info.Chat.String(), string(evt.Info.ID)); relErr != nil && b.logger != nil {
			b.logger.Warn("release unqueued message job failed", "chat", evt.Info.Chat.String(), "message_id", evt.Info.ID, "error", relErr)
		}
		relCancel()
		if b.logger != nil {
			b.logger.Debug("message persisted; awaiting sweeper pickup", "chat", evt.Info.Chat.String(), "message_id", evt.Info.ID)
		}
	}
}

func callLogFrom(meta types.BasicCallMeta) string {
	if !meta.CallCreator.IsEmpty() {
		return meta.CallCreator.String()
	}
	if !meta.From.IsEmpty() {
		return meta.From.String()
	}
	return "unknown"
}

func callLogTo(bot *Bot, meta types.BasicCallMeta) string {
	if !meta.GroupJID.IsEmpty() {
		return meta.GroupJID.String()
	}
	if bot != nil && bot.client != nil && bot.client.Store != nil && bot.client.Store.ID != nil {
		return bot.client.Store.ID.ToNonAD().String()
	}
	return "bot"
}

func (b *Bot) sweepOnce(ctx context.Context) {
	if b.jobProc == nil || b.client == nil || !b.client.IsConnected() {
		return
	}
	limit := b.workers
	if limit < 1 {
		limit = 1
	}
	jobs, err := b.jobs.ClaimNext(ctx, limit)
	if err != nil {
		if b.logger != nil {
			b.logger.Warn("claim pending message jobs failed", "error", err)
		}
		return
	}
	sem := make(chan struct{}, limit)
	for _, job := range jobs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		go func(job queue.Job) {
			defer func() { <-sem }()
			if err := b.jobProc.ProcessClaimed(ctx, job); err != nil && b.logger != nil {
				b.logger.Error("❌ recovered message processing failed",
					"from", job.SenderJID,
					"to", job.ChatJID,
					"message_id", job.MessageID,
					"reason", err,
				)
			}
		}(job)
	}
}

// autoApproveOnce processes pending group join requests once.
func (b *Bot) autoApproveOnce(ctx context.Context) {
	b.processPendingJoinRequests(ctx)
}

func (b *Bot) processPendingJoinRequests(ctx context.Context) {
	if b.groups == nil || b.client == nil || b.client.Store == nil || b.client.Store.ID == nil {
		return
	}
	if owner.IsPrivate() {
		return
	}

	joinedGroups, err := b.client.GetJoinedGroups(ctx)
	if err != nil {
		if b.logger != nil {
			b.logger.Debug("failed to get joined groups for auto-approve", "error", err)
		}
		return
	}

	for _, group := range joinedGroups {
		groupJID := group.JID.String()
		if b.moderation != nil {
			if cfg, err := b.moderation.GetGroupConfig(ctx, groupJID); err == nil && !cfg.BotEnabled {
				continue
			}
		}

		groupInfo, err := b.groups.GetInfo(ctx, groupJID)
		if err != nil {
			continue
		}

		botIsAdmin := false
		for _, p := range groupInfo.Participants {
			if p.JID == b.client.Store.ID.String() && p.IsAdmin {
				botIsAdmin = true
				break
			}
		}

		if !botIsAdmin {
			continue
		}

		reqs, err := b.groups.GetJoinRequests(ctx, groupJID)
		if err != nil || len(reqs) == 0 {
			continue
		}

		var toApprove []string
		var toReject []string

		for _, req := range reqs {
			userNum := jidUser(req.JID)
			blocked := false
			for _, blockedNum := range b.blockedNumbers {
				if jidUser(blockedNum) == userNum {
					blocked = true
					break
				}
			}

			if blocked {
				toReject = append(toReject, req.JID)
				if b.logger != nil {
					b.logger.Info("auto-rejecting join request from blocked number", "group", groupJID, "user", req.JID)
				}
			} else {
				toApprove = append(toApprove, req.JID)
				if b.logger != nil {
					b.logger.Info("auto-approving join request", "group", groupJID, "user", req.JID)
				}
			}
		}

		if len(toApprove) > 0 {
			if err := b.groups.UpdateJoinRequests(ctx, groupJID, toApprove, true); err != nil {
				if b.logger != nil {
					b.logger.Error("failed to auto-approve join requests", "group", groupJID, "error", err)
				}
			}
		}

		if len(toReject) > 0 {
			if err := b.groups.UpdateJoinRequests(ctx, groupJID, toReject, false); err != nil {
				if b.logger != nil {
					b.logger.Error("failed to auto-reject join requests", "group", groupJID, "error", err)
				}
			}
		}
	}
}

func jidUser(jid string) string {
	jid = strings.TrimSpace(jid)
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	return jid
}

func (b *Bot) enforceRestrictedMessage(ctx context.Context, evt *events.Message) bool {
	if b == nil {
		return false
	}
	return enforceRestrictedMessage(ctx, evt, b.moderation, b.groups, b.logger, b.botJIDs())
}

func (b *Bot) botJIDs() []string {
	if b == nil || b.client == nil || b.client.Store == nil {
		return nil
	}
	var jids []string
	if b.client.Store.ID != nil {
		jids = append(jids, b.client.Store.ID.ToNonAD().String())
	}
	if lid := b.client.Store.GetLID(); !lid.IsEmpty() {
		jids = append(jids, lid.ToNonAD().String())
	}
	return jids
}

func groupJoinerJIDs(evt *events.GroupInfo) []string {
	if evt == nil {
		return nil
	}
	jids := make([]string, 0, len(evt.Join))
	for _, joined := range evt.Join {
		jid := joined.ToNonAD().String()
		if jid != "" {
			jids = append(jids, jid)
		}
	}
	return jids
}

func enforceLinkBlacklistJoiners(
	ctx context.Context,
	groupJID string,
	joinerJIDs []string,
	store command.ModerationStore,
	groups command.GroupService,
	logger *slog.Logger,
	botJIDs []string,
) error {
	if strings.TrimSpace(groupJID) == "" || len(joinerJIDs) == 0 || store == nil || groups == nil {
		return nil
	}
	info, err := groups.GetInfo(ctx, groupJID)
	if err != nil {
		return fmt.Errorf("fetch group info: %w", err)
	}

	removals := make([]string, 0, len(joinerJIDs))
	seen := make(map[string]struct{}, len(joinerJIDs))
	for _, joiner := range joinerJIDs {
		aliases, removalJID := groupLinkBlacklistParticipant(info, joiner)
		blacklisted, err := store.IsLinkBlacklisted(ctx, groupJID, aliases)
		if err != nil {
			if logger != nil {
				logger.Error("check joining member against link blacklist", "group", groupJID, "jid", joiner, "error", err)
			}
			continue
		}
		if !blacklisted || removalJID == "" {
			continue
		}
		normalized := normalizeMessageJID(removalJID)
		if _, duplicate := seen[normalized]; duplicate {
			continue
		}
		seen[normalized] = struct{}{}
		removals = append(removals, removalJID)
	}
	if len(removals) == 0 {
		return nil
	}
	if !groupBotIsAdmin(info, botJIDs) {
		if logger != nil {
			logger.Warn("cannot remove blacklisted group joiner because bot is not an administrator", "group", groupJID, "members", removals)
		}
		return nil
	}
	if err := groups.UpdateParticipants(ctx, groupJID, removals, command.ParticipantRemove); err != nil {
		return fmt.Errorf("remove blacklisted joining members: %w", err)
	}
	if logger != nil {
		logger.Info("removed blacklisted group joiner", "group", groupJID, "members", removals)
	}
	return nil
}

func groupLinkBlacklistParticipant(info command.GroupInfo, target string) ([]string, string) {
	target = normalizeMessageJID(target)
	for _, participant := range info.Participants {
		aliases := make([]string, 0, 3)
		matches := false
		for _, raw := range []string{participant.JID, participant.LID, participant.PhoneNumber} {
			jid := normalizeMessageJID(raw)
			if jid == "" {
				continue
			}
			aliases = appendUniqueString(aliases, jid)
			if jid == target {
				matches = true
			}
		}
		if matches {
			removalJID := participant.JID
			if strings.TrimSpace(removalJID) == "" {
				removalJID = target
			}
			return aliases, removalJID
		}
	}
	return []string{target}, target
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func groupBotIsAdmin(info command.GroupInfo, botJIDs []string) bool {
	candidates := append([]string(nil), botJIDs...)
	candidates = append(candidates, info.BotJID, info.BotLID)
	for _, participant := range info.Participants {
		if !participant.IsAdmin && !participant.IsSuperAdmin {
			continue
		}
		for _, jid := range []string{participant.JID, participant.LID, participant.PhoneNumber} {
			if jidInList(jid, candidates) {
				return true
			}
		}
	}
	return false
}

func enforceRestrictedMessage(
	ctx context.Context,
	evt *events.Message,
	store command.ModerationStore,
	groups command.GroupService,
	logger *slog.Logger,
	botJIDs []string,
) bool {
	if evt == nil || evt.Message == nil || evt.Info.IsFromMe || !evt.Info.IsGroup ||
		evt.Info.IsGroupStatus || hasGroupStatusWrapper(evt.Message) {
		return false
	}
	if isRestrictCommandMessage(evt.Message) {
		return false
	}

	chat := evt.Info.Chat.ToNonAD().String()
	sender := evt.Info.Sender.ToNonAD().String()
	messageID := string(evt.Info.ID)
	if chat == "" || sender == "" || messageID == "" {
		return false
	}
	if jidInList(sender, botJIDs) || jidInList(evt.Info.SenderAlt.ToNonAD().String(), botJIDs) {
		return false
	}

	kind := classifyRestrictedKind(evt.Message)
	if kind == "" {
		return false
	}
	if store == nil {
		logRestrictionWarning(logger, "cannot check group message restrictions without moderation storage", chat, sender, messageID, nil)
		return false
	}

	cache := privacy.Default().Cache()
	if cache.IsBotRevoked(chat, messageID) {
		return true
	}
	senders := []string{sender}
	if senderAlt := evt.Info.SenderAlt.ToNonAD().String(); senderAlt != "" && senderAlt != sender {
		senders = append(senders, senderAlt)
	}
	restricted, err := store.IsGroupMessageRestricted(ctx, chat, senders, kind)
	if err != nil {
		logRestrictionWarning(logger, "check group message restriction failed", chat, sender, messageID, err)
		return false
	}
	if !restricted {
		return false
	}
	if groups == nil {
		logRestrictionWarning(logger, "cannot delete restricted message without group service", chat, sender, messageID, nil)
		return true
	}

	cache.MarkBotRevoked(chat, messageID)
	if err := groups.RevokeMessage(ctx, chat, sender, messageID); err != nil {
		logRestrictionWarning(logger, "delete restricted group message failed", chat, sender, messageID, err)
	}
	return true
}

func jidInList(jid string, candidates []string) bool {
	jid = normalizeMessageJID(jid)
	if jid == "" {
		return false
	}
	for _, candidate := range candidates {
		if jid == normalizeMessageJID(candidate) {
			return true
		}
	}
	return false
}

func normalizeMessageJID(jid string) string {
	jid = strings.ToLower(strings.TrimSpace(jid))
	user, server, ok := strings.Cut(jid, "@")
	if !ok || user == "" || server == "" {
		return ""
	}
	if device, _, hasDevice := strings.Cut(user, ":"); hasDevice {
		user = device
	}
	if user == "" {
		return ""
	}
	return user + "@" + server
}

func isRestrictCommandMessage(message *waE2E.Message) bool {
	name, _, ok := command.ParseArgs(extractText(message), command.CurrentPrefix())
	if !ok {
		return false
	}
	switch strings.ToLower(name) {
	case "restrict", "limit", "restrictmsg", "unrestrict":
		return true
	default:
		return false
	}
}

func logRestrictionWarning(logger *slog.Logger, message, chat, sender, messageID string, err error) {
	if logger == nil {
		slog.Warn(message, "chat", chat, "sender", sender, "message_id", messageID, "error", err)
		return
	}
	logger.Warn(message, "chat", chat, "sender", sender, "message_id", messageID, "error", err)
}

// classifyRestrictedKind returns the restrict category for a raw message, or
// "" when it carries none of the restrictable types.
func classifyRestrictedKind(message *waE2E.Message) string {
	if message == nil {
		return ""
	}
	message = unwrapMessage(message, 0)
	if message == nil {
		return ""
	}
	sticker, _ := unwrapStickerMessage(message, false, 0)
	switch {
	case sticker != nil:
		return "sticker"
	case message.GetVideoMessage() != nil || message.GetPtvMessage() != nil:
		return "video"
	case message.GetAudioMessage() != nil:
		return "audio"
	case message.GetDocumentMessage() != nil:
		return "document"
	case message.GetImageMessage() != nil:
		return "image"
	case message.GetConversation() != "" || message.GetExtendedTextMessage() != nil:
		return "text"
	}
	return ""
}
