package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	formatted := formatBanCheckResult(result, "+919562123456")
	for _, want := range []string{"*Status:* Not banned", "*Reason:* No ban on this number", "*Ban time:* —", "*API:* BanCheck API"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("formatted result missing %q: %s", want, formatted)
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
