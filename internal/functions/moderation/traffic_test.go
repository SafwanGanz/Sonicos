package moderation

import (
	"database/sql"
	"testing"

	"github.com/SafwanGanz/Sonicos/internal/queue"
	_ "github.com/mattn/go-sqlite3"
)

func TestTrafficBucketsExcludeOutgoingAndOldJobs(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = queue.New(ctx, db, "sqlite3", nil); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLStore(ctx, db, "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	const hour = 3600000
	for i, ts := range []int{hour - 1, hour, hour + 1, 24 * hour, 24*hour + 1} {
		fromMe := i == 4
		_, err = db.Exec("INSERT INTO sonicos_message_jobs(chat_jid,message_id,sender_jid,is_from_me,timestamp_ms,payload,available_at,created_at,updated_at) VALUES('g',?,'s',?,0,?,0,?,0)", i, fromMe, []byte{}, ts)
		if err != nil {
			t.Fatal(err)
		}
	}
	values, err := store.Traffic(ctx, hour)
	if err != nil || len(values) != 24 || values[0] != 2 || values[23] != 1 {
		t.Fatal(values, err)
	}
}
