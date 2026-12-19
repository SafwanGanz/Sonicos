package moderation

import (
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	_ "github.com/mattn/go-sqlite3"
)

func TestCommunityPersistenceAndWinner(t *testing.T) {
	ctx := t.Context()
	dsn := "file:" + filepath.Join(t.TempDir(), "scores.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	open := func() (*SQLStore, *sql.DB) {
		db, err := sql.Open("sqlite3", dsn)
		if err != nil {
			t.Fatal(err)
		}
		store, err := NewSQLStore(ctx, db, "sqlite3")
		if err != nil {
			t.Fatal(err)
		}
		return store, db
	}
	s, db := open()
	sun := time.Date(2026, 12, 13, 23, 58, 0, 0, time.UTC)
	for _, sec := range []int{0, 2, 59, 60} {
		if err := s.ScoreChat(ctx, "group", "a", "Ali", sun.Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := s.Profile(ctx, "group", "a", sun)
	if err != nil || profile.XP != 2 || profile.Streak != 1 || profile.Weekly != 2 {
		t.Fatal(profile, err)
	}
	if _, err = s.StartRound(ctx, "group", community.Round{Game: "Test", Answer: "42"}, sun); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, db = open()
	defer db.Close()
	round, err := s.StartRound(ctx, "group", community.Round{Game: "Replacement"}, sun)
	if err != nil || round.Game != "Test" {
		t.Fatal(round, err)
	}
	if _, won, err := s.Guess(ctx, "group", "a", "Ali", "wrong", sun); err != nil || won {
		t.Fatal("wrong guess consumed round", err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, user := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			_, won, err := s.Guess(ctx, "group", user, user, "42", sun.Add(65*time.Second))
			if err != nil {
				t.Error(err)
			}
			if won {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("winners %d", wins.Load())
	}
	players, err := s.Standings(ctx, "group", false, sun)
	if err != nil || len(players) == 0 || players[0].Wins != 1 || players[0].XP < 10 {
		t.Fatal(players, err)
	}
	if p, err := s.Profile(ctx, "another", "a", sun); err != nil || p.XP != 0 {
		t.Fatal("cross-group score", err)
	}
	mon := sun.Add(2 * time.Minute)
	if err = s.ScoreChat(ctx, "group", "a", "Ali", mon); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Profile(ctx, "group", "a", mon); err != nil || p.Weekly != 1 || p.Streak != 2 {
		t.Fatal(p, err)
	}
	if p, err := s.Profile(ctx, "group", "a", mon.Add(48*time.Hour)); err != nil || p.Streak != 0 {
		t.Fatal(p, err)
	}
	if err = s.ForgetPlayer(ctx, "group", "a"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Profile(ctx, "group", "a", mon); err != nil || p.XP != 0 {
		t.Fatal(p, err)
	}
	if _, err = s.StartRound(ctx, "group", community.Round{Answer: "yes"}, mon); err != nil {
		t.Fatal(err)
	}
	if r, won, err := s.Guess(ctx, "group", "a", "Ali", "yes", mon.Add(90*time.Second)); err != nil || won || r.Answer != "yes" {
		t.Fatal("expiry", r, won, err)
	}
}
