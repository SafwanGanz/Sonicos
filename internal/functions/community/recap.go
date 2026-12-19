package community

import "time"

type Leader struct {
	Name         string
	Rank, Points int
}

// Recap is a week-to-date snapshot of one group's opt-in community scores.
type Recap struct {
	Group, Period, Coverage string
	XP, Wins, Members       int
	XPLeaders, WinLeaders   []Leader
}

func WeekStart(t time.Time) time.Time {
	day := t.UTC().Truncate(24 * time.Hour)
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}
