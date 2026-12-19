package moderation

import (
	"context"
	"database/sql"
	"errors"
	"github.com/google/uuid"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
)

const playersDDL = `CREATE TABLE IF NOT EXISTS sonicos_players (
 chat TEXT NOT NULL, member_id TEXT NOT NULL, display_name TEXT NOT NULL,
 xp INTEGER NOT NULL, week_id BIGINT NOT NULL, weekly INTEGER NOT NULL,
 wins INTEGER NOT NULL, streak INTEGER NOT NULL, active_day BIGINT NOT NULL,
 last_chat BIGINT NOT NULL, PRIMARY KEY(chat,member_id))`
const roundsDDL = `CREATE TABLE IF NOT EXISTS sonicos_rounds (
 chat TEXT PRIMARY KEY, game TEXT NOT NULL, prompt TEXT NOT NULL,
 answer TEXT NOT NULL, expires BIGINT NOT NULL)`

const roundPromptsDDL = `CREATE TABLE IF NOT EXISTS sonicos_round_prompts (
 chat TEXT NOT NULL REFERENCES sonicos_rounds(chat) ON DELETE CASCADE,
 token TEXT PRIMARY KEY, message_id TEXT, UNIQUE(chat,message_id))`

type scoreExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// One conditional upsert applies the cooldown even with concurrent deliveries.
// Store aggregate points, never the contributing messages or unsuccessful guesses.
func (s *SQLStore) score(ctx context.Context, db scoreExecutor, chat, user, name string, now time.Time, win bool) error {
	xp, wins, chatTime := 1, 0, now.Unix()
	if win {
		xp, wins, chatTime = 10, 1, 0
	}
	name = strings.Join(strings.Fields(name), " ")
	if len([]rune(name)) > 48 {
		name = string([]rune(name)[:48])
	}
	_, err := db.ExecContext(ctx, s.rebind(`INSERT INTO sonicos_players
 (chat,member_id,display_name,xp,week_id,weekly,wins,streak,active_day,last_chat,weekly_wins)
 VALUES(?,?,?,?,?,?,?,1,?,?,?)
 ON CONFLICT(chat,member_id) DO UPDATE SET
 display_name=CASE WHEN excluded.display_name='' THEN sonicos_players.display_name ELSE excluded.display_name END,
 xp=sonicos_players.xp+excluded.xp,
 weekly=CASE WHEN sonicos_players.week_id=excluded.week_id THEN sonicos_players.weekly+excluded.xp ELSE excluded.xp END,
 weekly_wins=CASE WHEN sonicos_players.week_id=excluded.week_id THEN sonicos_players.weekly_wins+excluded.weekly_wins ELSE excluded.weekly_wins END,
 week_id=excluded.week_id,wins=sonicos_players.wins+excluded.wins,
 streak=CASE WHEN sonicos_players.active_day=excluded.active_day THEN sonicos_players.streak
 WHEN sonicos_players.active_day+1=excluded.active_day THEN sonicos_players.streak+1 ELSE 1 END,
 active_day=excluded.active_day,
 last_chat=CASE WHEN excluded.wins=1 THEN sonicos_players.last_chat ELSE excluded.last_chat END
 WHERE excluded.wins=1 OR excluded.last_chat>=sonicos_players.last_chat+60`),
		chat, user, name, xp, community.Week(now), xp, wins, now.Unix()/86400, chatTime, wins)
	return err
}
func (s *SQLStore) ScoreChat(ctx context.Context, chat, user, name string, now time.Time) error {
	return s.score(ctx, s.db, chat, user, name, now, false)
}
func (s *SQLStore) Profile(ctx context.Context, chat, user string, now time.Time) (community.Player, error) {
	var p community.Player
	var day, week int64
	err := s.db.QueryRowContext(ctx, s.rebind(`SELECT display_name,xp,weekly,week_id,wins,streak,active_day,
 (SELECT COUNT(*)+1 FROM sonicos_players q WHERE q.chat=p.chat AND q.xp>p.xp)
 FROM sonicos_players p WHERE chat=? AND member_id=?`), chat, user).Scan(&p.Name, &p.XP, &p.Weekly, &week, &p.Wins, &p.Streak, &day, &p.Rank)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if day < now.Unix()/86400-1 {
		p.Streak = 0
	}
	if week != community.Week(now) {
		p.Weekly = 0
	}
	return p, err
}
func (s *SQLStore) Standings(ctx context.Context, chat string, weekly bool, now time.Time) ([]community.Player, error) {
	query := "SELECT display_name,xp,CASE WHEN week_id=? THEN weekly ELSE 0 END,wins FROM sonicos_players WHERE chat=?"
	args := []any{community.Week(now), chat}
	if weekly {
		query += " AND week_id=? ORDER BY weekly DESC"
		args = append(args, community.Week(now))
	} else {
		query += " ORDER BY xp DESC"
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(query+", member_id LIMIT 10"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []community.Player{}
	for rows.Next() {
		var p community.Player
		if err := rows.Scan(&p.Name, &p.XP, &p.Weekly, &p.Wins); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *SQLStore) StartRound(ctx context.Context, chat string, r community.Round, now time.Time) (community.Round, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, s.rebind(`INSERT INTO sonicos_rounds(chat,game,prompt,answer,expires) VALUES(?,?,?,?,?)
 ON CONFLICT(chat) DO UPDATE SET game=excluded.game,prompt=excluded.prompt,answer=excluded.answer,expires=excluded.expires
 WHERE sonicos_rounds.expires<=?`), chat, r.Game, r.Prompt, r.Answer, now.Unix()+90, now.Unix())
	if err != nil {
		return r, err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return r, err
	}
	if changed != 0 {
		if _, err = tx.ExecContext(ctx, s.rebind("DELETE FROM sonicos_round_prompts WHERE chat=?"), chat); err != nil {
			return r, err
		}
	}
	if err = tx.QueryRowContext(ctx, s.rebind("SELECT game,prompt,answer,expires FROM sonicos_rounds WHERE chat=?"), chat).Scan(&r.Game, &r.Prompt, &r.Answer, &r.Expires); err != nil {
		return r, err
	}
	r.Token = uuid.NewString()
	if _, err = tx.ExecContext(ctx, s.rebind("INSERT INTO sonicos_round_prompts(chat,token) VALUES(?,?)"), chat, r.Token); err != nil {
		return r, err
	}
	return r, tx.Commit()
}

// Consume the winning answer and award XP in one transaction. A second
// contestant or a retried WhatsApp delivery cannot claim the same round.
func (s *SQLStore) Guess(ctx context.Context, chat, user, name, answer string, now time.Time) (community.Round, bool, error) {
	return s.GuessPrompt(ctx, chat, user, name, answer, "", now)
}

func (s *SQLStore) BindPrompt(ctx context.Context, token, messageID string) error {
	_, err := s.db.ExecContext(ctx, s.rebind("UPDATE sonicos_round_prompts SET message_id=? WHERE token=?"), messageID, token)
	return err
}
func (s *SQLStore) IsRoundPrompt(ctx context.Context, chat, id string, now time.Time) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.rebind("SELECT COUNT(*) FROM sonicos_round_prompts p JOIN sonicos_rounds r ON r.chat=p.chat WHERE p.chat=? AND p.message_id=? AND r.expires>?"), chat, id, now.Unix()).Scan(&n)
	return n > 0, err
}
func (s *SQLStore) GuessPrompt(ctx context.Context, chat, user, name, answer, promptID string, now time.Time) (community.Round, bool, error) {
	var r community.Round
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, false, err
	}
	defer tx.Rollback()
	scope := "chat=?"
	args := []any{chat}
	if promptID != "" {
		// Under PostgreSQL READ COMMITTED a concurrent round replacement may
		// otherwise change the row while a DELETE uses its earlier prompt snapshot.
		if s.isPostgres {
			var locked string
			err = tx.QueryRowContext(ctx, s.rebind("SELECT chat FROM sonicos_rounds WHERE chat=? FOR UPDATE"), chat).Scan(&locked)
			if errors.Is(err, sql.ErrNoRows) {
				return r, false, nil
			}
			if err != nil {
				return r, false, err
			}
		}
		scope += " AND EXISTS (SELECT 1 FROM sonicos_round_prompts WHERE chat=? AND message_id=?)"
		args = append(args, chat, promptID)
	}
	deleteArgs := append(append([]any(nil), args...), now.Unix(), answer)
	err = tx.QueryRowContext(ctx, s.rebind("DELETE FROM sonicos_rounds WHERE "+scope+" AND (expires<=? OR answer=?) RETURNING game,prompt,answer,expires"), deleteArgs...).Scan(&r.Game, &r.Prompt, &r.Answer, &r.Expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, s.rebind("SELECT expires FROM sonicos_rounds WHERE "+scope), args...).Scan(&r.Expires)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return r, false, err
	}
	if err != nil {
		return r, false, err
	}
	won := r.Expires > now.Unix()
	if won {
		if err = s.score(ctx, tx, chat, user, name, now, true); err != nil {
			return r, false, err
		}
	}
	return r, won, tx.Commit()
}
func (s *SQLStore) ClearRound(ctx context.Context, chat string) error {
	_, err := s.db.ExecContext(ctx, s.rebind("DELETE FROM sonicos_rounds WHERE chat=?"), chat)
	return err
}
func (s *SQLStore) ForgetPlayer(ctx context.Context, chat, user string) error {
	_, err := s.db.ExecContext(ctx, s.rebind("DELETE FROM sonicos_players WHERE chat=? AND member_id=?"), chat, user)
	return err
}
