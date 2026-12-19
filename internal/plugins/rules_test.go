package plugins

import (
	"context"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
)

func TestRuleWatcherHonorsScopeAndConditions(t *testing.T) {
	ctx := t.Context()
	store := newTierTestSQLStore(t)
	r, err := store.SaveRule(ctx, automation.Rule{Name: "Hours", Group: "123@g.us", Trigger: "contains", Pattern: "hours", Condition: "reply", Text: "Hello {{sender}}", Cooldown: 30, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	msg := command.Message{Group: true, Chat: r.Group, SenderName: "Ali", Text: "Opening HOURS?", ModerationStore: store}
	calls := 0
	check := func(want int) {
		err := watchRules(ctx, msg, func(_ context.Context, res command.Reply) error {
			calls++
			if res.Text != "Hello Ali" {
				t.Error(res.Text)
			}
			return nil
		})
		if err != nil || calls != want {
			t.Fatalf("calls=%d want %d err=%v", calls, want, err)
		}
	}
	check(0)
	msg.QuotedMessageID = "m"
	msg.Chat = "other@g.us"
	check(0)
	msg.Chat = r.Group
	msg.FromMe = true
	check(0)
	msg.FromMe = false
	check(1)
	check(1)
}
