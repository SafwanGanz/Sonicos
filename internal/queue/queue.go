package queue

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Queue is a durable, database-backed processing queue. It persists an accepted
// inbound message before any work is handed off, collapses duplicate deliveries
// via a composite primary key, claims jobs atomically, and recovers jobs left in
// the processing state after a crash. All state transitions are atomic
// conditional updates; on PostgreSQL, concurrent claimers use SKIP LOCKED.
type Queue struct {
	db     *sql.DB
	driver string
	logger *slog.Logger
	lease  time.Duration
	now    func() time.Time
}

// New creates the queue and ensures its schema exists.
func New(ctx context.Context, db *sql.DB, driver string, logger *slog.Logger) (*Queue, error) {
	if db == nil {
		return nil, fmt.Errorf("queue requires a database handle")
	}
	if logger == nil {
		logger = slog.Default()
	}
	q := &Queue{lease: DefaultLease, db: db, driver: driver, logger: logger, now: func() time.Time { return time.Now().UTC() }}
	if err := q.createTable(ctx); err != nil {
		return nil, err
	}
	return q, nil
}

func (q *Queue) createTable(ctx context.Context) error {
	// PostgreSQL has no BLOB type; use bytea there and blob for SQLite.
	payloadType := "BLOB"
	if q.driver == "pgx" {
		payloadType = "bytea"
	}
	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s (
	chat_jid     TEXT    NOT NULL,
	message_id   TEXT    NOT NULL,
	sender_jid   TEXT    NOT NULL,
	is_from_me   INTEGER NOT NULL DEFAULT 0,
	is_group     INTEGER NOT NULL DEFAULT 0,
	timestamp_ms BIGINT  NOT NULL,
	payload      %s    NOT NULL,
	status       TEXT    NOT NULL DEFAULT 'pending',
	attempts     INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT %d,
	last_error   TEXT,
	available_at BIGINT  NOT NULL,
	locked_at    BIGINT,
	created_at   BIGINT  NOT NULL,
	updated_at   BIGINT  NOT NULL,
	PRIMARY KEY (chat_jid, message_id)
);
CREATE INDEX IF NOT EXISTS idx_%s_dispatch ON %s (status, available_at);
CREATE INDEX IF NOT EXISTS idx_%s_locked ON %s (status, locked_at);
CREATE INDEX IF NOT EXISTS idx_%s_cleanup ON %s (status, updated_at);
CREATE INDEX IF NOT EXISTS idx_%s_traffic ON %s (is_from_me, created_at);`,
		tableName, payloadType, DefaultMaxAttempts,
		tableName, tableName,
		tableName, tableName,
		tableName, tableName,
		tableName, tableName)
	_, err := q.db.ExecContext(ctx, ddl)
	return err
}

// rebind converts ? placeholders to $N for the pgx driver.
func (q *Queue) rebind(query string) string {
	if q.driver != "pgx" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(fmt.Sprintf("%d", n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
