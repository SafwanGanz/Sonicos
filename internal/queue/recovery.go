package queue

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Job is a single durable unit of work representing one inbound WhatsApp
// message. The full protobuf payload is stored so the message can be faithfully
// reconstructed after an application restart.
type Job struct {
	ChatJID     string
	MessageID   string
	SenderJID   string
	IsFromMe    bool
	IsGroup     bool
	TimestampMs int64
	Payload     []byte
	Attempts    int
	MaxAttempts int
}

// Recover resets jobs stuck in processing (e.g. after a crash) back to pending
// and returns pending jobs that are ready to be dispatched.
func (q *Queue) Recover(ctx context.Context, limit int) ([]Job, error) {
	now := q.now()
	if _, err := q.db.ExecContext(ctx, q.rebind(fmt.Sprintf(`
UPDATE %s SET status = 'pending', locked_at = NULL, available_at = ?, updated_at = ?
WHERE status = 'processing' AND locked_at IS NOT NULL AND locked_at < ?`, tableName)),
		now.UnixMilli(), now.UnixMilli(), now.Add(-q.lease).UnixMilli()); err != nil {
		return nil, fmt.Errorf("reset stuck message jobs: %w", err)
	}
	if limit <= 0 {
		return nil, nil
	}
	rows, err := q.db.QueryContext(ctx, q.rebind(fmt.Sprintf(`
SELECT chat_jid, message_id, sender_jid, is_from_me, is_group, timestamp_ms, payload, attempts, max_attempts
FROM %s
WHERE status = 'pending' AND available_at <= ?
ORDER BY created_at ASC
LIMIT ?`, tableName)), now.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("select pending message jobs: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		var j Job
		var isFromMe, isGroup int
		if err := rows.Scan(&j.ChatJID, &j.MessageID, &j.SenderJID, &isFromMe, &isGroup, &j.TimestampMs, &j.Payload, &j.Attempts, &j.MaxAttempts); err != nil {
			return nil, fmt.Errorf("scan message job: %w", err)
		}
		j.IsFromMe = isFromMe != 0
		j.IsGroup = isGroup != 0
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// scanJobs reads a result set of job rows into a slice.
func scanJobs(rows *sql.Rows) ([]Job, error) {
	var jobs []Job
	for rows.Next() {
		var j Job
		var isFromMe, isGroup int
		if err := rows.Scan(&j.ChatJID, &j.MessageID, &j.SenderJID, &isFromMe, &isGroup, &j.TimestampMs, &j.Payload, &j.Attempts, &j.MaxAttempts); err != nil {
			return nil, fmt.Errorf("scan message job: %w", err)
		}
		j.IsFromMe = isFromMe != 0
		j.IsGroup = isGroup != 0
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// eventFromJob reconstructs the original whatsmeow event from a stored job.
func eventFromJob(j Job) (*events.Message, error) {
	chat, err := types.ParseJID(j.ChatJID)
	if err != nil {
		return nil, fmt.Errorf("parse chat JID %q: %w", j.ChatJID, err)
	}
	sender, err := types.ParseJID(j.SenderJID)
	if err != nil {
		return nil, fmt.Errorf("parse sender JID %q: %w", j.SenderJID, err)
	}
	var msg waE2E.Message
	if err := proto.Unmarshal(j.Payload, &msg); err != nil {
		return nil, fmt.Errorf("unmarshal message payload: %w", err)
	}
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     chat,
				Sender:   sender,
				IsFromMe: j.IsFromMe,
				IsGroup:  j.IsGroup,
			},
			ID:        types.MessageID(j.MessageID),
			Timestamp: time.UnixMilli(j.TimestampMs).UTC(),
		},
		Message: &msg,
	}, nil
}
