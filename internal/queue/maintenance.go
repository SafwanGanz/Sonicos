package queue

import (
	"context"
	"time"
)

// Configure both stores before starting workers.
func (q *Queue) SetCommandTimeout(d time.Duration)       { q.lease = d + time.Minute }
func (s *memoryStore) SetCommandTimeout(d time.Duration) { s.lease = d + time.Minute }

// Attempt numbers fence stale workers after recovery.
func (q *Queue) refresh(ctx context.Context, chat, id string, attempt int) (bool, error) {
	now := q.now().UnixMilli()
	result, err := q.db.ExecContext(ctx, q.rebind(`UPDATE sonicos_message_jobs SET locked_at=?,updated_at=?
 WHERE chat_jid=? AND message_id=? AND attempts=? AND status='processing'`), now, now, chat, id, attempt)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// Prune in bounded batches so upgrades do not block startup on large databases.
func (q *Queue) Prune(ctx context.Context) error {
	cutoff := q.now().Add(-Retention).UnixMilli()
	_, err := q.db.ExecContext(ctx, q.rebind(`DELETE FROM sonicos_message_jobs
 WHERE (chat_jid,message_id) IN (SELECT chat_jid,message_id FROM sonicos_message_jobs
 WHERE status IN ('completed','failed') AND updated_at < ? ORDER BY updated_at LIMIT 2000)`), cutoff)
	if err != nil {
		return err
	}
	// Scrub terminal messages left by older releases without resetting their age.
	_, err = q.db.ExecContext(ctx, q.rebind(`UPDATE sonicos_message_jobs SET payload=?,last_error=NULL
 WHERE (chat_jid,message_id) IN (SELECT chat_jid,message_id FROM sonicos_message_jobs
 WHERE status IN ('completed','failed') AND length(payload)>0 LIMIT 500)`), []byte{})
	return err
}
