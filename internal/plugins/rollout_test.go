package plugins

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestNewCommandsRegistered(t *testing.T) {
	r, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"doctor", "short", "tasks", "catchup", "auto", "shazam", "bancheck", "statsban"} {
		c, ok := r.Lookup(name)
		if !ok {
			t.Fatalf("%s missing", name)
		}
		if name == "doctor" && c.Permission != string(command.PermOwner) {
			t.Fatal("doctor must be owner only")
		}
		if name == "auto" && c.Permission != string(command.PermGroupAdmin) {
			t.Fatal("auto must be admin only")
		}
	}
}

func TestCatchupIsolation(t *testing.T) {
	s := catchupStore{sessions: map[string]*catchupSession{}}
	msg := command.Message{Group: true, Chat: "a", Text: "ordinary", Timestamp: time.Now()}
	s.remember(msg)
	if _, on := s.snapshot("a", time.Time{}); on {
		t.Fatal("must be opt-in")
	}
	s.start("a")
	defer s.stop("a", nil)
	msg.Timestamp = time.Now()
	msg.IsViewOnce = true
	s.remember(msg)
	msg.IsViewOnce = false
	msg.Timestamp = time.Now().Add(-time.Hour)
	s.remember(msg)
	if lines, _ := s.snapshot("a", time.Time{}); len(lines) != 0 {
		t.Fatal("private or historical text saved")
	}
	msg.Timestamp = time.Now()
	for i := range 201 {
		msg.Text = fmt.Sprint(i)
		s.remember(msg)
	}
	if lines, on := s.snapshot("a", time.Time{}); !on || len(lines) != 200 || lines[0] != "1" {
		t.Fatal("wrong history window")
	}
	if _, on := s.snapshot("b", time.Time{}); on {
		t.Fatal("group history leaked")
	}
	s.stop("a", nil)
	if _, on := s.snapshot("a", time.Time{}); on {
		t.Fatal("history not cleared")
	}
}

type recognitionTransport func(*http.Request) (*http.Response, error)

func (f recognitionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRecognitionUpload(t *testing.T) {
	client := &http.Client{Transport: recognitionTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.audd.io/" || req.FormValue("api_token") != "example" {
			t.Fatal("bad recognition request")
		}
		file, _, err := req.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || string(data) != "sample" {
			t.Fatal("wrong sample")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","result":{"title":"Title","artist":"Artist","song_link":"https://example.com/"}}`))}, nil
	})}
	song, err := identifySong(t.Context(), client, "example", []byte("sample"))
	if err != nil || song == nil || song.Artist != "Artist" || song.SongLink == "" {
		t.Fatal("bad song match", err)
	}
}

func TestShazamWorksWithoutAUDDToken(t *testing.T) {
	t.Setenv("AUDD_API_TOKEN", "")
	var got command.Reply
	if err := recognizeCmd(t.Context(), command.Message{}, nil, func(_ context.Context, r command.Reply) error {
		got = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Text, "AUDD_API_TOKEN") || !strings.Contains(got.Text, "Reply to regular audio or video") {
		t.Fatalf("expected shazam to prompt for media without requiring AUDD_API_TOKEN, got %q", got.Text)
	}
}

func TestAutomationPersistsGroupRules(t *testing.T) {
	store := newTierTestSQLStore(t)
	msg := command.Message{Group: true, Chat: "group", Sender: "123@s.whatsapp.net", ModerationStore: store, GroupService: &fakeModGroupService{info: command.GroupInfo{Participants: []command.GroupParticipant{{JID: "123@s.whatsapp.net", IsAdmin: true}}}}}
	for _, line := range []string{"when rules | Be kind", "every 7d Weekly meeting"} {
		err := automationCmd(t.Context(), msg, strings.Fields(line), func(_ context.Context, r command.Reply) error { t.Log(r.Text); return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	items, err := store.ListFAQ(t.Context(), msg.Chat)
	if err != nil || len(items) != 1 || items[0].Response != "Be kind" {
		t.Fatal("FAQ not saved", err)
	}
	reminders, err := store.ListReminders(t.Context(), msg.Chat)
	if err != nil || len(reminders) != 1 || reminders[0].IntervalSec != 604800 {
		t.Fatal("schedule not saved", err)
	}
}
