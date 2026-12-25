package shuttumani

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestCheckHealthUsesPublishedEndpointAndResponse(t *testing.T) {
	client, err := NewClient("https://shuttumani.test/base")
	if err != nil {
		t.Fatal(err)
	}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != "https://shuttumani.test/base/health" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		return response(http.StatusOK, `{"status":"ok","app":"Shuttumani","environment":"development"}`), nil
	})}
	health, err := client.CheckHealth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if health.Status != "ok" || health.App != "Shuttumani" {
		t.Fatalf("unexpected health response: %+v", health)
	}
}

func TestCheckHealthReportsHTTPAndSchemaFailuresWithoutResponseBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{name: "server error", code: http.StatusServiceUnavailable, body: `{"private":"do not repeat"}`},
		{name: "unexpected health status", code: http.StatusOK, body: `{"status":"starting"}`},
		{name: "malformed response", code: http.StatusOK, body: `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient("https://shuttumani.test")
			if err != nil {
				t.Fatal(err)
			}
			client.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return response(tc.code, tc.body), nil
			})}
			if _, err := client.CheckHealth(context.Background()); err == nil {
				t.Fatal("expected health check error")
			} else if tc.name == "server error" && strings.Contains(err.Error(), "do not repeat") {
				t.Fatalf("error exposed response body: %v", err)
			}
		})
	}
}

func TestNewClientDefaultsAndValidatesBaseURL(t *testing.T) {
	client, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	if client.baseURL != DefaultBaseURL {
		t.Fatalf("got default base URL %q", client.baseURL)
	}
	if _, err := NewClient("file:///tmp/api"); err == nil {
		t.Fatal("expected invalid scheme error")
	}
}

func TestCheckHealthReturnsCancellation(t *testing.T) {
	client, err := NewClient("https://shuttumani.test")
	if err != nil {
		t.Fatal(err)
	}
	client.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.Canceled
	})}
	_, err = client.CheckHealth(context.Background())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation to propagate, got %v", err)
	}
}
