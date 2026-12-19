package queue

import (
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestQueueLifecycle(t *testing.T) { checkLifecycle(t, openTestQueue(t)) }

func TestPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("SONICOS_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// A temporary schema keeps tests isolated from existing application tables.
	if _, err = db.Exec("CREATE TEMP TABLE test_scope (id int); SET search_path TO pg_temp"); err != nil {
		t.Fatal(err)
	}
	q, err := New(t.Context(), db, "pgx", nil)
	if err != nil {
		t.Fatal(err)
	}
	checkLifecycle(t, q)
}

func checkLifecycle(t *testing.T, q *Queue) {
	ctx := t.Context()
	now := time.Now()
	q.now = func() time.Time { return now }
	q.SetCommandTimeout(10 * time.Minute)
	evt := makeQueueTestEvent("123", "m", "private text")
	chat := evt.Info.Chat.String()
	if ok, err := q.EnqueueAndClaim(ctx, evt); !ok || err != nil {
		t.Fatal(err)
	}
	now = now.Add(9 * time.Minute)
	if jobs, err := q.ClaimNext(ctx, 1); err != nil || len(jobs) != 0 {
		t.Fatal("reclaimed active command", err)
	}
	now = now.Add(3 * time.Minute)
	jobs, err := q.ClaimNext(ctx, 1)
	if err != nil || len(jobs) != 1 || jobs[0].Attempts != 2 {
		t.Fatal("expected recovery", err)
	}
	if err = q.Complete(ctx, chat, "m", 1); err != nil {
		t.Fatal(err)
	}
	if err = q.Fail(ctx, chat, "m", 1, 5, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.refresh(ctx, chat, "m", 2); err != nil || !ok {
		t.Fatal("stale attempt changed current job", err)
	}
	if err = q.Complete(ctx, chat, "m", 2); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = q.db.QueryRow("SELECT length(payload) FROM sonicos_message_jobs WHERE status='completed'").Scan(&n); err != nil || n != 0 {
		t.Fatal("payload retained", err)
	}
	if ok, err := q.Enqueue(ctx, evt); err != nil || ok {
		t.Fatal("duplicate accepted", err)
	}
	if _, err = q.Enqueue(ctx, makeQueueTestEvent("123", "pending", "pending")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(Retention + time.Minute)
	if err = q.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.Enqueue(ctx, evt); err != nil || !ok {
		t.Fatal("expired key retained", err)
	}
	if _, ok, err := q.Claim(ctx, chat, "pending"); err != nil || !ok {
		t.Fatal("pending job lost", err)
	}
}

func TestStaleReleaseDoesNotLoseNewToken(t *testing.T) {
	s := NewMemory()
	ctx := t.Context()
	old, _, _ := s.Begin(ctx, "id")
	s.keys["id"] = memoryEntry{token: old, expiry: time.Now().Add(-time.Second)}
	if _, ok, err := s.Begin(ctx, "id"); !ok || err != nil {
		t.Fatal("expired key blocked", err)
	}
	_ = s.Release(ctx, "id", old)
	if _, ok, err := s.Begin(ctx, "id"); ok || err != nil {
		t.Fatal("new token lost", err)
	}
}

func TestFailedAndLegacyPayloadCleanup(t *testing.T) {
	q := openTestQueue(t)
	ctx := t.Context()
	evt := makeQueueTestEvent("456", "retry", "private")
	if ok, err := q.EnqueueAndClaim(ctx, evt); !ok || err != nil {
		t.Fatal(err)
	}
	chat := evt.Info.Chat.String()
	if err := q.Fail(ctx, chat, "retry", 1, 5, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.db.QueryRow("SELECT length(payload) FROM sonicos_message_jobs WHERE status='pending'").Scan(&n); err != nil || n == 0 {
		t.Fatal("retry lost payload", err)
	}
	if _, err := q.db.Exec("UPDATE sonicos_message_jobs SET status='processing', attempts=5"); err != nil {
		t.Fatal(err)
	}
	if err := q.Fail(ctx, chat, "retry", 5, 5, nil); err != nil {
		t.Fatal(err)
	}
	if err := q.db.QueryRow("SELECT length(payload) FROM sonicos_message_jobs WHERE status='failed'").Scan(&n); err != nil || n != 0 {
		t.Fatal("final failure retained payload", err)
	}
	if _, err := q.db.Exec("UPDATE sonicos_message_jobs SET status='completed',payload=?", []byte("legacy")); err != nil {
		t.Fatal(err)
	}
	if err := q.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.db.QueryRow("SELECT length(payload) FROM sonicos_message_jobs").Scan(&n); err != nil || n != 0 {
		t.Fatal("legacy payload retained", err)
	}
}
