package api

import (
	"strings"
	"testing"
	"time"
)

func TestCommunityPrivacy(t *testing.T) {
	server, store, token := newTestAPIServer(t)
	const group = "1203630001@g.us"
	const path = "/community?group=" + group
	h := server.Handler()
	if r := doAuthRequest(t, h, "", "GET", path, nil); r.Code != 401 {
		t.Fatal(r.Code)
	}
	for chat, name := range map[string]string{group: "Ali", "other@g.us": "Other"} {
		if err := store.ScoreChat(t.Context(), chat, "hidden@s.whatsapp.net", name, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		r := doAuthRequest(t, h, token, "GET", path, nil)
		if r.Code != 200 {
			t.Fatal(r.Code)
		}
		return r.Body.String()
	}
	if s := read(); strings.Contains(s, "Ali") {
		t.Fatal(s)
	}
	if err := store.SetGroupConfigField(t.Context(), group, "community_enabled", "1"); err != nil {
		t.Fatal(err)
	}
	if s := read(); !strings.Contains(s, "Ali") || strings.Contains(s, "hidden") || strings.Contains(s, "Other") {
		t.Fatal(s)
	}
}
