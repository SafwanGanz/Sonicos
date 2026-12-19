// Package community contains the shared scoring and challenge rules.
package community

import (
	"context"
	"time"
)

type Player struct {
	Name   string `json:"name"`
	XP     int    `json:"xp"`
	Weekly int    `json:"weekly"`
	Wins   int    `json:"wins"`
	Streak int    `json:"-"`
	Rank   int    `json:"-"`
}

func (p Player) Level() int { return 1 + p.XP/100 }
func (p Player) Badges() []string {
	var b []string
	if p.XP > 0 {
		b = append(b, "First steps")
	}
	if p.Wins >= 1 {
		b = append(b, "Quick thinker")
	}
	if p.Wins >= 10 {
		b = append(b, "Quiz ace")
	}
	if p.Streak >= 3 {
		b = append(b, "Regular")
	}
	if p.Streak >= 7 {
		b = append(b, "Seven days")
	}
	if p.XP >= 500 {
		b = append(b, "All-star")
	}
	return b
}

type Round struct {
	Game, Prompt, Answer, Token string
	Expires                     int64
}
type Store interface {
	ScoreChat(context.Context, string, string, string, time.Time) error
	Profile(context.Context, string, string, time.Time) (Player, error)
	Standings(context.Context, string, bool, time.Time) ([]Player, error)
	StartRound(context.Context, string, Round, time.Time) (Round, error)
	Guess(context.Context, string, string, string, string, time.Time) (Round, bool, error)
	BindPrompt(context.Context, string, string) error
	IsRoundPrompt(context.Context, string, string, time.Time) (bool, error)
	GuessPrompt(context.Context, string, string, string, string, string, time.Time) (Round, bool, error)
	ClearRound(context.Context, string) error
	ForgetPlayer(context.Context, string, string) error
}

// Weeks begin on Monday at 00:00 UTC.
func Week(t time.Time) int64 { return (t.Unix()/86400 + 3) / 7 }
