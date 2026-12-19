package moderation

import (
	"context"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
)

func (s *SQLStore) ensureWeeklyWins(ctx context.Context) error {
	if s.isPostgres {
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE sonicos_players ADD COLUMN IF NOT EXISTS weekly_wins INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	} else {
		var exists int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('sonicos_players') WHERE name='weekly_wins'").Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := s.db.ExecContext(ctx, "ALTER TABLE sonicos_players ADD COLUMN weekly_wins INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
	}
	_, err := s.db.ExecContext(ctx, s.rebind("INSERT INTO sonicos_bot_settings(key,value,updated_at) VALUES ('weekly_wins_since','1',?) ON CONFLICT(key) DO NOTHING"), time.Now().Unix())
	return err
}

func (s *SQLStore) WeeklyRecap(ctx context.Context, chat string, now time.Time) (community.Recap, error) {
	start := community.WeekStart(now)
	r := community.Recap{Period: start.Format("02 Jan") + " – " + now.UTC().Format("02 Jan 2006") + " UTC"}
	// Window totals include every participant. Both rankings come from the same database snapshot.
	rows, err := s.db.QueryContext(ctx, s.rebind(`WITH ranked AS (
 SELECT display_name, weekly, weekly_wins,COUNT(*) OVER() AS members,
 SUM(weekly) OVER() AS xp,SUM(weekly_wins) OVER() AS wins,
 RANK() OVER(ORDER BY weekly DESC) AS xp_rank,
 RANK() OVER(ORDER BY weekly_wins DESC) AS win_rank,
 ROW_NUMBER() OVER(ORDER BY weekly DESC, member_id) AS xp_pos,
 ROW_NUMBER() OVER(ORDER BY weekly_wins DESC, member_id) AS win_pos
 FROM sonicos_players WHERE chat=? AND week_id=? AND weekly>0
 ), leaders AS (
 SELECT 0 AS kind,display_name,weekly AS points,xp_rank AS place,xp_pos AS pos,members,xp,wins FROM ranked WHERE xp_pos<=5
 UNION ALL SELECT 1,display_name,weekly_wins,win_rank,win_pos,members,xp,wins FROM ranked WHERE win_pos<=5 AND weekly_wins>0
 ) SELECT kind,display_name,points,place,members,xp,wins FROM leaders ORDER BY kind,pos`), chat, community.Week(now))
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind int
		var l community.Leader
		if err = rows.Scan(&kind, &l.Name, &l.Points, &l.Rank, &r.Members, &r.XP, &r.Wins); err != nil {
			return r, err
		}
		if l.Name == "" {
			l.Name = "Group member"
		}
		if kind == 0 {
			r.XPLeaders = append(r.XPLeaders, l)
		} else {
			r.WinLeaders = append(r.WinLeaders, l)
		}
	}
	if err = rows.Err(); err != nil {
		return r, err
	}
	var since int64
	if err = s.db.QueryRowContext(ctx, "SELECT updated_at FROM sonicos_bot_settings WHERE key='weekly_wins_since'").Scan(&since); err != nil {
		return r, err
	}
	if since > start.Unix() {
		r.Coverage = "Wins counted from " + time.Unix(since, 0).UTC().Format("02 Jan, 15:04 UTC")
	}
	return r, nil
}
