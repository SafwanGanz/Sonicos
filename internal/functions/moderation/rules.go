package moderation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
	"github.com/google/uuid"
)

const rulesDDL = `CREATE TABLE IF NOT EXISTS sonicos_rules (
 id TEXT PRIMARY KEY, group_jid TEXT NOT NULL, enabled INTEGER NOT NULL,
 definition TEXT NOT NULL, next_at BIGINT NOT NULL, last_at BIGINT NOT NULL DEFAULT 0,
 runs BIGINT NOT NULL DEFAULT 0, revision BIGINT NOT NULL DEFAULT 1)`

func (s *SQLStore) Rules(ctx context.Context, group string) ([]automation.Rule, error) {
	if group != "" {
		return s.readRules(ctx, "WHERE group_jid=? AND enabled=1 AND next_at=0 ORDER BY id", group)
	}
	return s.readRules(ctx, "ORDER BY last_at DESC,id")
}
func (s *SQLStore) DueRules(ctx context.Context, now int64) ([]automation.Rule, error) {
	return s.readRules(ctx, "WHERE enabled=1 AND next_at>0 AND next_at<=? ORDER BY next_at LIMIT 50", now)
}
func (s *SQLStore) readRules(ctx context.Context, filter string, args ...any) ([]automation.Rule, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind("SELECT definition,next_at,last_at,runs,revision FROM sonicos_rules "+filter), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []automation.Rule{}
	for rows.Next() {
		var raw string
		var r automation.Rule
		var next, last, runs, rev int64
		if err = rows.Scan(&raw, &next, &last, &runs, &rev); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		r.Next, r.Last, r.Runs, r.Revision = next, last, runs, rev
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLStore) SaveRule(ctx context.Context, r automation.Rule) (automation.Rule, error) {
	if err := r.Validate(); err != nil {
		return r, err
	}
	create := r.ID == ""
	if create {
		r.ID = uuid.NewString()
		r.Revision = 0
	}
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	r.Runs, r.Last = 0, 0
	if r.Interval > 0 && r.Enabled && r.Next <= time.Now().Unix() {
		r.Next += ((time.Now().Unix()-r.Next)/r.Interval + 1) * r.Interval
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	if create {
		_, err = s.db.ExecContext(ctx, s.rebind("INSERT INTO sonicos_rules(id,group_jid,enabled,definition,next_at) VALUES(?,?,?,?,?)"), r.ID, r.Group, enabled, string(raw), r.Next)
		r.Revision = 1
		return r, err
	}
	result, err := s.db.ExecContext(ctx, s.rebind("UPDATE sonicos_rules SET group_jid=?,enabled=?,definition=?,next_at=?,revision=revision+1 WHERE id=? AND revision=?"), r.Group, enabled, string(raw), r.Next, r.ID, r.Revision)
	if err != nil {
		return r, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return r, automation.Conflict
	}
	r.Revision++
	return r, nil
}
func (s *SQLStore) DeleteRule(ctx context.Context, id string, rev int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.rebind("DELETE FROM sonicos_rules WHERE id=? AND revision=?"), id, rev)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Claim before delivery to avoid duplicate sends across overlapping workers.
// Missed intervals collapse into a single occurrence after a restart.
func (s *SQLStore) ClaimRule(ctx context.Context, r automation.Rule, now int64) (bool, error) {
	next := r.Next
	if r.Trigger == "schedule" {
		if next > now || r.Interval < 600 {
			return false, nil
		}
		next += ((now-next)/r.Interval + 1) * r.Interval
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`UPDATE sonicos_rules SET last_at=?,runs=runs+1,next_at=?
 WHERE id=? AND revision=? AND enabled=1 AND next_at=? AND last_at<=?`), now, next, r.ID, r.Revision, r.Next, now-r.Cooldown)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Traffic aggregates the current UTC hour and 23 preceding hours without reading message bodies.
func (s *SQLStore) Traffic(ctx context.Context, start int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind("SELECT created_at / 3600000, COUNT(*) FROM sonicos_message_jobs WHERE created_at>=? AND is_from_me=0 GROUP BY 1"), start)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make([]int64, 24)
	for rows.Next() {
		var hour, count int64
		if err = rows.Scan(&hour, &count); err != nil {
			return nil, err
		}
		if i := hour - start/3600000; i >= 0 && i < 24 {
			values[i] = count
		}
	}
	return values, rows.Err()
}
