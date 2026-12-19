// Package automation defines dashboard rules and the shared dry-run/live matcher.
package automation

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

type Rule struct {
	ID        string `json:"id"`
	Group     string `json:"group"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Trigger   string `json:"trigger"`
	Pattern   string `json:"pattern"`
	Condition string `json:"condition"`
	Text      string `json:"text"`
	Cooldown  int64  `json:"cooldown"`
	Interval  int64  `json:"interval"`
	Next      int64  `json:"next"`
	Last      int64  `json:"last"`
	Runs      int64  `json:"runs"`
	Revision  int64  `json:"revision"`
}

type Sample struct {
	Text    string `json:"text"`
	Mention bool   `json:"mention"`
	Reply   bool   `json:"reply"`
	Sender  string `json:"sender"`
}

type Store interface {
	Rules(context.Context, string) ([]Rule, error)
	SaveRule(context.Context, Rule) (Rule, error)
	DeleteRule(context.Context, string, int64) (bool, error)
	ClaimRule(context.Context, Rule, int64) (bool, error)
	DueRules(context.Context, int64) ([]Rule, error)
}

var Conflict = errors.New("rule has changed or was deleted, reload and try again")

func (r *Rule) Validate() error {
	r.Name = strings.TrimSpace(r.Name)
	r.Text = strings.TrimSpace(r.Text)
	r.Pattern = strings.TrimSpace(r.Pattern)
	if r.Name == "" || len([]rune(r.Name)) > 80 || r.Text == "" || len([]rune(r.Text)) > 2000 {
		return errors.New("provide a name up to 80 characters and a message up to 2000 characters")
	}
	if !strings.HasSuffix(r.Group, "@g.us") {
		return errors.New("choose a WhatsApp group")
	}
	switch r.Trigger {
	case "schedule":
		if strings.Contains(r.Text, "{{sender}}") {
			return errors.New("scheduled messages have no sender")
		}
		if r.Interval%60 != 0 || r.Interval < 600 || r.Interval > 31536000 || r.Next <= 0 || r.Next > 253402300799 {
			return errors.New("provide a start time and repeat interval between 10 minutes and 365 days")
		}
		r.Condition = "any"
		r.Cooldown = 0
		r.Pattern = ""
	case "contains", "exact", "regex":
		if r.Pattern == "" || len(r.Pattern) > 240 {
			return errors.New("enter a match pattern up to 240 bytes")
		}
		if r.Trigger == "regex" {
			if _, err := regexp.Compile(r.Pattern); err != nil {
				return errors.New("invalid regular expression")
			}
		}
		if r.Condition != "any" && r.Condition != "mention" && r.Condition != "reply" {
			return errors.New("choose a valid condition")
		}
		if r.Cooldown < 5 || r.Cooldown > 86400 {
			return errors.New("cooldown must be between 5 and 86400 seconds")
		}
		r.Interval = 0
		r.Next = 0
	default:
		return errors.New("unknown trigger")
	}
	return nil
}

func (r Rule) Match(s Sample) bool {
	if r.Condition == "mention" && !s.Mention || r.Condition == "reply" && !s.Reply {
		return false
	}
	text := strings.TrimSpace(s.Text)
	if text == "" {
		return false
	}
	switch r.Trigger {
	case "contains":
		return strings.Contains(strings.ToLower(text), strings.ToLower(r.Pattern))
	case "exact":
		return strings.EqualFold(text, r.Pattern)
	case "regex":
		ok, _ := regexp.MatchString(r.Pattern, text)
		return ok
	}
	return false
}

func (r Rule) Render(s Sample) string {
	name := strings.TrimSpace(s.Sender)
	if name == "" {
		name = "there"
	}
	return strings.ReplaceAll(r.Text, "{{sender}}", name)
}
