package lfm3

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRealtimeURL(t *testing.T) {
	got, err := realtimeURL("http://127.0.0.1:8080/v1/", "LiquidAI/LFM3-Audio-2B-GGUF:Q4_K_M")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "ws" || u.Path != "/v1/realtime" || u.Query().Get("model") != "LiquidAI/LFM3-Audio-2B-GGUF:Q4_K_M" {
		t.Fatalf("unexpected realtime URL: %s", got)
	}
}

func TestRealtimeURLUsesConfiguredServerByDefault(t *testing.T) {
	got, err := realtimeURL("", "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "wss" || u.Host != "ai.safwanganz.tech" || u.Path != "/v1/realtime" || u.Query().Get("model") != defaultModel {
		t.Fatalf("unexpected default realtime URL: %s", got)
	}
}

func TestRealtimeProtocolAudioAndResponseEvents(t *testing.T) {
	type receivedEvent struct {
		Type  string `json:"type"`
		Audio string `json:"audio"`
	}
	events := make(chan receivedEvent, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != defaultModel {
			t.Errorf("unexpected request URL %s", r.URL.String())
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept WebSocket: %v", err)
			return
		}
		defer conn.CloseNow()
		write := func(value any) {
			data, _ := json.Marshal(value)
			if err := conn.Write(r.Context(), websocket.MessageText, data); err != nil {
				t.Errorf("write event: %v", err)
			}
		}
		write(map[string]any{"type": "session.created", "session": map[string]any{"audio": map[string]any{"input": map[string]any{"format": map[string]any{"rate": 16000}}, "output": map[string]any{"format": map[string]any{"rate": 24000}}}}})
		_, data, err := conn.Read(r.Context())
		if err != nil {
			t.Errorf("read session.update: %v", err)
			return
		}
		var first receivedEvent
		_ = json.Unmarshal(data, &first)
		events <- first
		write(map[string]any{"type": "session.updated", "session": map[string]any{"audio": map[string]any{"input": map[string]any{"format": map[string]any{"rate": 16000}}, "output": map[string]any{"format": map[string]any{"rate": 24000}}}}})
		for range 4 {
			_, data, err = conn.Read(r.Context())
			if err != nil {
				return
			}
			var event receivedEvent
			_ = json.Unmarshal(data, &event)
			events <- event
			if event.Type == "response.create" {
				write(map[string]any{"type": "response.output_text.delta", "delta": "hello"})
				write(map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString([]byte{1, 0, 2, 0})})
				return
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	baseURL := server.URL + "/v1"
	session, err := Dial(ctx, Config{BaseURL: baseURL, Instructions: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.InputRate != 16000 || session.OutputRate != 24000 {
		t.Fatalf("audio rates = %d/%d, want 16000/24000", session.InputRate, session.OutputRate)
	}
	update := <-events
	if update.Type != "session.update" {
		t.Fatalf("first client event = %q", update.Type)
	}
	pcm := []byte{0x10, 0x20, 0x30, 0x40}
	if err := session.AppendAudio(ctx, pcm); err != nil {
		t.Fatal(err)
	}
	if err := session.CompleteTurn(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"input_audio_buffer.append", "input_audio_buffer.commit", "response.create"} {
		got := <-events
		if got.Type != want {
			t.Fatalf("client event = %q, want %q", got.Type, want)
		}
		if got.Type == "input_audio_buffer.append" {
			decoded, err := base64.StdEncoding.DecodeString(got.Audio)
			if err != nil || string(decoded) != string(pcm) {
				t.Fatalf("appended PCM = %v, err=%v", decoded, err)
			}
		}
	}
	textEvent, err := session.Read(ctx)
	if err != nil || textEvent.Type != "response.output_text.delta" || textEvent.Delta != "hello" {
		t.Fatalf("text event = %#v, err=%v", textEvent, err)
	}
	audioEvent, err := session.Read(ctx)
	if err != nil || audioEvent.Type != "response.output_audio.delta" {
		t.Fatalf("audio event = %#v, err=%v", audioEvent, err)
	}
}

func TestRealtimeErrorEvent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		data, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"code": "server_error", "message": "model unavailable"}})
		_ = conn.Write(r.Context(), websocket.MessageText, data)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := Dial(ctx, Config{BaseURL: server.URL + "/v1"})
	if err == nil || !strings.Contains(err.Error(), "model unavailable") {
		t.Fatalf("Dial error = %v, want server error", err)
	}
}

func TestSessionCloseSendsNormalWebSocketClose(t *testing.T) {
	closed := make(chan websocket.StatusCode, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		data, _ := json.Marshal(map[string]any{"type": "session.created", "session": map[string]any{"audio": map[string]any{"output": map[string]any{"format": map[string]any{"rate": 24000}}}}})
		_ = conn.Write(r.Context(), websocket.MessageText, data)
		_, _, err = conn.Read(r.Context()) // session.update
		if err != nil {
			return
		}
		data, _ = json.Marshal(map[string]any{"type": "session.updated", "session": map[string]any{"audio": map[string]any{"input": map[string]any{"format": map[string]any{"rate": 16000}}, "output": map[string]any{"format": map[string]any{"rate": 24000}}}}})
		_ = conn.Write(r.Context(), websocket.MessageText, data)
		_, _, err = conn.Read(r.Context())
		var closeErr websocket.CloseError
		if errors.As(err, &closeErr) {
			closed <- closeErr.Code
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	session, err := Dial(ctx, Config{BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-closed:
		if code != websocket.StatusNormalClosure {
			t.Fatalf("close code = %v, want normal closure", code)
		}
	case <-ctx.Done():
		t.Fatal("server did not observe WebSocket cleanup")
	}
}

func TestAppendAudioRejectsInvalidPCM(t *testing.T) {
	if err := (&Session{}).AppendAudio(context.Background(), []byte{1}); err == nil {
		t.Fatal("expected odd-length PCM16 payload to fail")
	}
}
