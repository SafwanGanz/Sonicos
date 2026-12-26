package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestNormalizeBanCheckNumber(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: " +91 (9562) 123-456 ", want: "+919562123456", ok: true},
		{input: "15551234567:4@s.whatsapp.net", want: "15551234567", ok: true},
		{input: "123456", ok: false},
		{input: "1234567abc", ok: false},
		{input: "1234567890123456", ok: false},
	}
	for _, tt := range tests {
		got, err := normalizeBanCheckNumber(tt.input)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("normalizeBanCheckNumber(%q) = %q, %v; want %q, ok=%v", tt.input, got, err, tt.want, tt.ok)
		}
	}
}

func TestBanCheckCardStatus(t *testing.T) {
	tests := []struct {
		status string
		want   string
	}{
		{status: "Banned", want: "BANNED"},
		{status: "Not banned", want: "ACTIVE"},
		{status: "Registered", want: "ACTIVE"},
		{status: "Checking", want: "UNKNOWN"},
	}
	for _, tt := range tests {
		if got := banCheckCardStatus(tt.status); got != tt.want {
			t.Errorf("banCheckCardStatus(%q) = %q, want %q", tt.status, got, tt.want)
		}
	}
}

func TestBanCheckCardTimestampUsesResultTime(t *testing.T) {
	fallback := time.Date(2026, time.December, 30, 0, 0, 0, 0, time.UTC)
	banTime := time.Date(2026, time.December, 27, 1, 15, 0, 0, time.UTC)
	checkedAt := time.Date(2026, time.December, 28, 1, 15, 0, 0, time.UTC)
	result := banCheckResult{
		BanTime:   json.RawMessage(`"2026-12-27T01:15:00Z"`),
		CheckedAt: json.RawMessage(`"2026-12-28T01:15:00Z"`),
	}
	if got := banCheckCardTimestamp(result, fallback); !got.Equal(banTime) {
		t.Fatalf("card timestamp = %s, want ban time %s", got, banTime)
	}

	result.BanTime = json.RawMessage(`null`)
	if got := banCheckCardTimestamp(result, fallback); !got.Equal(checkedAt) {
		t.Fatalf("card timestamp = %s, want checked_at %s", got, checkedAt)
	}

	result.CheckedAt = nil
	if got := banCheckCardTimestamp(result, fallback); !got.Equal(fallback) {
		t.Fatalf("card timestamp = %s, want fallback %s", got, fallback)
	}
}

func TestBanCheckerEndpointUsesEnvironmentOverrideAndDefault(t *testing.T) {
	t.Setenv("WHATSBANCHECK_API_URL", "")
	if got := banCheckerEndpoint(); got != banCheckerAPIURL {
		t.Fatalf("default endpoint = %q, want %q", got, banCheckerAPIURL)
	}

	const override = "https://example.test/check"
	t.Setenv("WHATSBANCHECK_API_URL", "  "+override+"  ")
	if got := banCheckerEndpoint(); got != override {
		t.Fatalf("configured endpoint = %q, want %q", got, override)
	}
}

func TestFetchBanCheckSendsExpectedRequestAndFormatsResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet ||
			r.URL.Query().Get("number") != "+919562123456" ||
			r.URL.Query().Get("refresh") != "1" ||
			r.Header.Get("X-API-Key") != "test-key" {
			t.Errorf("unexpected request: %s %s headers=%v", r.Method, r.URL.String(), r.Header)
		}
		_, _ = w.Write([]byte(`{"number":"+919562123456","status":"Not banned","reason":"No ban on this number","ban_time":null,"ban_reason":null,"appeal_time":null,"credit":"BanCheck API"}`))
	}))
	defer server.Close()

	result, err := fetchBanCheck(context.Background(), server.Client(), server.URL, "test-key", "+919562123456")
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := formatBanCheckResult(result, "+919562123456")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"*Status:* Not banned", "*Reason:* No ban on this number", "*Ban time:* —", "*API:* BanCheck API"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("formatted result missing %q: %s", want, formatted)
		}
	}
}

func TestBanCheckTimesUseKolkataTimezoneAnd12HourFormat(t *testing.T) {
	appealTime, err := json.Marshal(time.Date(2026, time.December, 27, 10, 15, 0, 0, time.UTC).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	caption, err := formatBanCheckResult(banCheckResult{
		Number:     "+919562123456",
		Status:     "Banned",
		BanTime:    json.RawMessage(`"2026-12-27T01:15:00Z"`),
		AppealTime: appealTime,
	}, "+919562123456")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"*Ban time:* 27 Dec 2026, 06:45 AM", "*Appeal time:* 27 Dec 2026, 03:45 PM"} {
		if !strings.Contains(caption, want) {
			t.Errorf("formatted caption missing %q: %s", want, caption)
		}
	}
}

func TestStatsBanRepliesWithCardAndAPIResultCaption(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"number":"+919562123456","status":"Not banned","reason":"No ban on this number","ban_time":null,"ban_reason":null,"appeal_time":null,"credit":"BanCheck API"}`))
	}))
	defer server.Close()

	t.Setenv("WHATSBANCHECK_API_URL", server.URL)
	t.Setenv("WHATSBANCHECK_API_KEY", "test-key")
	originalClient := banCheckerHTTPClient
	banCheckerHTTPClient = server.Client()
	defer func() { banCheckerHTTPClient = originalClient }()

	var got command.Reply
	err := banCheckNumber(t.Context(), command.Message{}, []string{"+919562123456"}, func(_ context.Context, reply command.Reply) error {
		got = reply
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Image == nil || len(got.Image.Data) == 0 {
		t.Fatal("expected statsban to attach a card image")
	}
	if got.Image.MIMEType != "image/jpeg" || got.Image.Width != 1200 || got.Image.Height != 384 {
		t.Fatalf("unexpected image metadata: %+v", got.Image)
	}
	for _, want := range []string{"*Status:* Not banned", "*Reason:* No ban on this number", "*API:* BanCheck API"} {
		if !strings.Contains(got.Image.Caption, want) {
			t.Errorf("caption missing %q: %s", want, got.Image.Caption)
		}
	}
}

func TestFetchBanCheckRejectsAPIErrorAndMalformedResult(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		wantErr    string
	}{
		{name: "http error", statusCode: http.StatusUnauthorized, body: `{}`, wantErr: "401 Unauthorized"},
		{name: "malformed result", statusCode: http.StatusOK, body: `{"number":"12345678"}`, wantErr: "did not include a status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := fetchBanCheck(context.Background(), server.Client(), server.URL, "test-key", "12345678")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("fetchBanCheck error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}
