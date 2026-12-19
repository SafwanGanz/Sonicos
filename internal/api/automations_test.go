package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
)

func TestDashboardRuleLifecycle(t *testing.T) {
	server, store, token := newTestAPIServer(t)
	h := server.Handler()
	for _, endpoint := range []string{"/traffic", "/automations"} {
		if got := doAuthRequest(t, h, "", "GET", endpoint, nil); got.Code != http.StatusUnauthorized {
			t.Fatal("unauthenticated", got.Code)
		}
	}
	rule := automation.Rule{Group: "1203630001@g.us", Name: "Guidelines", Text: "Hi {{sender}}!", Trigger: "regex", Pattern: "(?i)^rules$", Condition: "mention", Enabled: true, Cooldown: 60}
	test := func(method string, preview bool, want int) string {
		res := doAuthRequest(t, h, token, method, "/automations", map[string]any{"rule": rule, "preview": preview, "sample": automation.Sample{Text: "RULES", Sender: "Ali", Mention: true}})
		if res.Code != want {
			t.Fatalf("%s got %d: %s", method, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	list := func(want int) []automation.Rule {
		var rules []automation.Rule
		if err := json.Unmarshal([]byte(test("GET", false, 200)), &rules); err != nil || len(rules) != want {
			t.Fatal(rules, err)
		}
		return rules
	}
	var result struct {
		Matched bool
		Message string
	}
	if err := json.Unmarshal([]byte(test("POST", true, 200)), &result); err != nil || !result.Matched || result.Message != "Hi Ali!" {
		t.Fatal(result, err)
	}
	list(0)
	test("POST", false, 200)
	rule = list(1)[0]
	test("POST", true, 200)
	if list(1)[0].Runs != 0 {
		t.Fatal("test fired automation")
	}
	rule.Enabled = false
	test("POST", false, 200)
	test("POST", false, 409)
	if active, err := store.Rules(t.Context(), rule.Group); err != nil || len(active) != 0 {
		t.Fatal("paused automation active", err)
	}
	rule = list(1)[0]
	test("DELETE", false, 200)
	list(0)
	rule.ID = ""
	rule.Enabled = true
	rule.Pattern = "["
	test("POST", false, 400)
	rule.Pattern = "ok"
	rule.Group = "unknown@g.us"
	test("POST", false, 400)
}

func TestScheduleClaimsAndCooldown(t *testing.T) {
	_, store, _ := newTestAPIServer(t)
	ctx := t.Context()
	start := time.Now().Unix() + 3600
	rule, err := store.SaveRule(ctx, automation.Rule{Group: "1203630001@g.us", Name: "Meeting", Text: "Standup", Trigger: "schedule", Interval: 600, Next: start, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.DueRules(ctx, start-1); err != nil || len(got) != 0 {
		t.Fatal("early", err)
	}
	if got, err := store.DueRules(ctx, start); err != nil || len(got) != 1 {
		t.Fatal("missing", err)
	}
	claim := func(at int64, want bool) {
		ok, err := store.ClaimRule(ctx, rule, at)
		if err != nil || ok != want {
			t.Fatalf("claim(%d) = %v, %v", at, ok, err)
		}
	}
	claim(start+1801, true)
	claim(start+1801, false)
	rules, err := store.Rules(ctx, "")
	if err != nil || len(rules) != 1 || rules[0].Next != start+2400 || rules[0].Runs != 1 {
		t.Fatal("missed intervals", rules, err)
	}
	rule, err = store.SaveRule(ctx, automation.Rule{Group: rule.Group, Name: "Hello", Text: "Hello", Trigger: "exact", Pattern: "hi", Condition: "any", Enabled: true, Cooldown: 60})
	if err != nil {
		t.Fatal(err)
	}
	claim(start, true)
	claim(start+59, false)
	claim(start+60, true)
}
