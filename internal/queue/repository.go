package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Enqueue persists the message and reports whether it was newly inserted. A
// false return means the message was already seen (duplicate) and must not be
// processed again.
func (q *Queue) Enqueue(ctx context.Context, evt *events.Message) (bool, error) {
	return q.enqueue(ctx, evt, false)
}

// EnqueueAndClaim persists the message directly in the processing state
// (attempts=1, locked_at=now) in a single SQL statement, returning true if newly
// inserted or false if already seen. Callers must either execute the job via
// Processor.ProcessPreClaimed or call ReleaseToPending if handoff fails.
func (q *Queue) EnqueueAndClaim(ctx context.Context, evt *events.Message) (bool, error) {
	return q.enqueue(ctx, evt, true)
}

func (q *Queue) enqueue(ctx context.Context, evt *events.Message, claimNow bool) (bool, error) {
	if evt == nil || evt.Message == nil || evt.Info.ID == "" {
		return false, nil
	}
	payload, err := proto.Marshal(evt.Message)
	if err != nil {
		return false, fmt.Errorf("marshal message payload: %w", err)
	}
	now := q.now()
	nowMs := now.UnixMilli()
	status := "pending"
	attempts := 0
	var lockedAt sql.NullInt64
	if claimNow {
		status = "processing"
		attempts = 1
		lockedAt = sql.NullInt64{Int64: nowMs, Valid: true}
	}
	res, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(`
INSERT INTO %s (chat_jid, message_id, sender_jid, is_from_me, is_group, timestamp_ms, payload, status, attempts, max_attempts, available_at, locked_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (chat_jid, message_id) DO NOTHING`, tableName)),
		evt.Info.Chat.String(),
		string(evt.Info.ID),
		evt.Info.Sender.ToNonAD().String(),
		boolToInt(evt.Info.IsFromMe),
		boolToInt(evt.Info.IsGroup),
		evt.Info.Timestamp.UTC().UnixMilli(),
		payload,
		status,
		attempts,
		DefaultMaxAttempts,
		nowMs,
		lockedAt,
		nowMs,
		nowMs,
	)
	if err != nil {
		return false, fmt.Errorf("enqueue message job: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, nil
	}
	return affected > 0, nil
}

// ReleaseToPending reverts a pre-claimed initial job (attempts=1, status='processing')
// back to 'pending' so the recovery sweeper can pick it up when worker handoff fails.
func (q *Queue) ReleaseToPending(ctx context.Context, chatJID, messageID string) error {
	now := q.now()
	_, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(`
UPDATE %s
SET status = 'pending', attempts = 0, locked_at = NULL, updated_at = ?
WHERE chat_jid = ? AND message_id = ? AND status = 'processing' AND attempts = 1`, tableName)),
		now.UnixMilli(), chatJID, messageID)
	if err != nil {
		return fmt.Errorf("release pre-claimed message job: %w", err)
	}
	return nil
}

// Claim atomically transitions a pending job into processing and returns the
// incremented attempt count. It returns claimed=false when the job is not in a
// claimable state (already processed, already in flight, or not yet available).
// On PostgreSQL the conditional UPDATE ... RETURNING uses row-level locking so
// concurrent claimers never double-process a job.
func (q *Queue) Claim(ctx context.Context, chatJID, messageID string) (attempts int, claimed bool, err error) {
	now := q.now()
	err = q.db.QueryRowContext(ctx, q.rebind(fmt.Sprintf(`
UPDATE %s
SET status = 'processing', attempts = attempts + 1, locked_at = ?, updated_at = ?
WHERE chat_jid = ? AND message_id = ? AND status = 'pending' AND available_at <= ?
RETURNING attempts`, tableName)),
		now.UnixMilli(), now.UnixMilli(), chatJID, messageID, now.UnixMilli()).Scan(&attempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("claim message job: %w", err)
	}
	return attempts, true, nil
}

// Complete marks a job as successfully processed.
func (q *Queue) Complete(ctx context.Context, chatJID, messageID string, attempt int) error {
	now := q.now()
	_, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(
		"UPDATE %s SET status = 'completed', payload = ?, last_error = NULL, locked_at = NULL, updated_at = ? WHERE chat_jid = ? AND message_id = ? AND status = 'processing' AND attempts = ?", tableName)),
		[]byte{}, now.UnixMilli(), chatJID, messageID, attempt)
	return err
}

// Fail records a processing failure and either schedules a bounded retry with
// exponential backoff or marks the job permanently failed once attempts are
// exhausted.
func (q *Queue) Fail(ctx context.Context, chatJID, messageID string, attempts, maxAttempts int, cause error) error {
	now := q.now()
	message := ""
	if cause != nil {
		message = cause.Error()
		if len(message) > 500 {
			message = message[:500]
		}
	}
	permanent := maxAttempts <= 0 || attempts >= maxAttempts
	status := "pending"
	availableAt := now.Add(backoff(attempts)).UnixMilli()
	if permanent {
		status = "failed"
		message = "" // External errors may echo message content.
		availableAt = now.UnixMilli()
	}
	_, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(`
UPDATE %s
SET payload = CASE WHEN ? = 1 THEN ? ELSE payload END, status = ?, available_at = ?, locked_at = NULL, last_error = ?, updated_at = ?
WHERE chat_jid = ? AND message_id = ? AND status = 'processing' AND attempts = ?`, tableName)),
		boolToInt(permanent), []byte{}, status, availableAt, message, now.UnixMilli(), chatJID, messageID, attempts)
	return err
}

// ClaimNext claims up to limit pending jobs and returns them (already in the
// processing state). On PostgreSQL it uses FOR UPDATE SKIP LOCKED so concurrent
// claimers never pick the same row; on SQLite it selects then claims each row
// atomically. It is used by the recovery sweeper.
func (q *Queue) ClaimNext(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		return nil, nil
	}
	now := q.now()
	// Reset jobs stuck in processing (e.g. after a crash) back to pending.
	if _, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(`
UPDATE %s SET status = 'pending', locked_at = NULL, available_at = ?, updated_at = ?
WHERE status = 'processing' AND locked_at IS NOT NULL AND locked_at < ?`, tableName)),
		now.UnixMilli(), now.UnixMilli(), now.Add(-q.lease).UnixMilli()); err != nil {
		return nil, fmt.Errorf("reset stuck message jobs: %w", err)
	}
	if q.driver == "pgx" {
		rows, err := q.db.QueryContext(ctx, q.rebind(fmt.Sprintf(`
WITH picked AS (
	SELECT chat_jid, message_id FROM %s
	WHERE status = 'pending' AND available_at <= ?
	ORDER BY created_at ASC
	FOR UPDATE SKIP LOCKED
	LIMIT ?
)
UPDATE %s SET status = 'processing', attempts = attempts + 1, locked_at = ?, updated_at = ?
WHERE (chat_jid, message_id) IN (SELECT chat_jid, message_id FROM picked)
RETURNING chat_jid, message_id, sender_jid, is_from_me, is_group, timestamp_ms, payload, attempts, max_attempts`, tableName, tableName)),
			now.UnixMilli(), limit, now.UnixMilli(), now.UnixMilli())
		if err != nil {
			return nil, fmt.Errorf("claim next message jobs: %w", err)
		}
		defer rows.Close()
		return scanJobs(rows)
	}

	// SQLite fallback: select candidates then claim each atomically.
	candidates, err := q.selectPending(ctx, limit)
	if err != nil {
		return nil, err
	}
	var claimed []Job
	for _, c := range candidates {
		attempts, ok, err := q.Claim(ctx, c.ChatJID, c.MessageID)
		if err != nil {
			return claimed, err
		}
		if ok {
			c.Attempts = attempts
			claimed = append(claimed, c)
		}
	}
	return claimed, nil
}

func (q *Queue) selectPending(ctx context.Context, limit int) ([]Job, error) {
	rows, err := q.db.QueryContext(ctx, q.rebind(fmt.Sprintf(`
SELECT chat_jid, message_id, sender_jid, is_from_me, is_group, timestamp_ms, payload, attempts, max_attempts
FROM %s
WHERE status = 'pending' AND available_at <= ?
ORDER BY created_at ASC
LIMIT ?`, tableName)), q.now().UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("select pending message jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

// EventFromJob reconstructs the original whatsmeow event from a stored job.
func (q *Queue) EventFromJob(j Job) (*events.Message, error) {
	return eventFromJob(j)
}

// jobToEvent is a package-internal alias used by recovery.
func jobToEvent(j Job) (*events.Message, error) { return eventFromJob(j) }
