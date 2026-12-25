// Package lfm3 implements llama.cpp's documented realtime conversation subset
// used by LFM3-Audio. It does not assume the full OpenAI Realtime API surface.
package lfm3

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

const (
	DefaultBaseURL = "https://ai.safwanganz.tech/v1"
	defaultModel   = "LiquidAI/LFM3-Audio-2B-GGUF:Q4_K_M"
	inputRate      = 16000
)

// Config selects a model served by llama.cpp.
type Config struct {
	BaseURL      string
	Model        string
	Instructions string
}

// Session owns one llama.cpp realtime conversation.
type Session struct {
	conn       *websocket.Conn
	writeMu    sync.Mutex
	closeOnce  sync.Once
	InputRate  int
	OutputRate int
}

// Event is the subset of server events needed by LFM3 realtime conversation.
type Event struct {
	Type    string          `json:"type"`
	Delta   string          `json:"delta"`
	Text    string          `json:"text"`
	Session json.RawMessage `json:"session"`
	Error   *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

// Dial opens /v1/realtime, selects the configured model, and waits for the
// session.updated acknowledgement before returning.
func Dial(ctx context.Context, cfg Config) (*Session, error) {
	u, err := realtimeURL(cfg.BaseURL, cfg.Model)
	if err != nil {
		return nil, err
	}
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, fmt.Errorf("connect llama.cpp realtime endpoint: %w", err)
	}
	conn.SetReadLimit(16 << 20)
	fail := func(err error) (*Session, error) {
		conn.CloseNow()
		return nil, err
	}
	createdInputRate, createdOutputRate := 0, 0
	for {
		event, err := readEvent(ctx, conn)
		if err != nil {
			return fail(fmt.Errorf("wait for llama.cpp session.created: %w", err))
		}
		if event.Type == "error" {
			return fail(serverError(event))
		}
		if event.Type == "session.created" {
			createdInputRate, createdOutputRate = sessionAudioRates(event.Session)
			break
		}
	}

	instructions := strings.TrimSpace(cfg.Instructions)
	update := map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"type":              "realtime",
			"instructions":      instructions,
			"output_modalities": []string{"text", "audio"},
			"audio": map[string]any{
				"input": map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": inputRate}},
			},
		},
	}
	if err := writeEvent(ctx, conn, update); err != nil {
		return fail(fmt.Errorf("send llama.cpp session.update: %w", err))
	}
	for {
		event, err := readEvent(ctx, conn)
		if err != nil {
			return fail(fmt.Errorf("wait for llama.cpp session.updated: %w", err))
		}
		if event.Type == "error" {
			return fail(serverError(event))
		}
		if event.Type != "session.updated" {
			continue
		}
		inputSampleRate, outputSampleRate := sessionAudioRates(event.Session)
		if inputSampleRate == 0 {
			inputSampleRate = createdInputRate
		}
		if outputSampleRate == 0 {
			outputSampleRate = createdOutputRate
		}
		if inputSampleRate == 0 {
			inputSampleRate = inputRate
		}
		if outputSampleRate == 0 {
			return fail(errors.New("llama.cpp session.updated omitted audio.output.format.rate"))
		}
		return &Session{conn: conn, InputRate: inputSampleRate, OutputRate: outputSampleRate}, nil
	}
}

func sessionAudioRates(raw json.RawMessage) (inputSampleRate, outputSampleRate int) {
	var session struct {
		Audio struct {
			Input struct {
				Format struct {
					Rate int `json:"rate"`
				} `json:"format"`
			} `json:"input"`
			Output struct {
				Format struct {
					Rate int `json:"rate"`
				} `json:"format"`
			} `json:"output"`
		} `json:"audio"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &session) != nil {
		return 0, 0
	}
	return session.Audio.Input.Format.Rate, session.Audio.Output.Format.Rate
}

func realtimeURL(baseURL, model string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid LFM3_BASE_URL %q", baseURL)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("LFM3_BASE_URL must use http, https, ws, or wss")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/realtime"
	q := u.Query()
	if model = strings.TrimSpace(model); model == "" {
		model = defaultModel
	}
	q.Set("model", model)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func readEvent(ctx context.Context, conn *websocket.Conn) (Event, error) {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return Event{}, err
	}
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		return Event{}, fmt.Errorf("decode llama.cpp realtime event: %w", err)
	}
	return event, nil
}

func writeEvent(ctx context.Context, conn *websocket.Conn, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

func serverError(event Event) error {
	if event.Error == nil {
		return errors.New("llama.cpp realtime server returned an error")
	}
	return fmt.Errorf("llama.cpp realtime error (%s): %s", event.Error.Code, event.Error.Message)
}

// AppendAudio sends one raw PCM16 mono chunk using the documented event shape.
func (s *Session) AppendAudio(ctx context.Context, pcm16 []byte) error {
	if len(pcm16) == 0 || len(pcm16)%2 != 0 {
		return fmt.Errorf("LFM3 audio chunk must contain an even, non-zero number of PCM16 bytes")
	}
	return s.send(ctx, map[string]any{
		"type":  "input_audio_buffer.append",
		"audio": base64.StdEncoding.EncodeToString(pcm16),
	})
}

// CompleteTurn commits the buffered audio then requests native audio/text output.
func (s *Session) CompleteTurn(ctx context.Context) error {
	if err := s.send(ctx, map[string]any{"type": "input_audio_buffer.commit"}); err != nil {
		return fmt.Errorf("commit LFM3 audio turn: %w", err)
	}
	if err := s.send(ctx, map[string]any{"type": "response.create", "response": map[string]any{"output_modalities": []string{"text", "audio"}}}); err != nil {
		return fmt.Errorf("request LFM3 response: %w", err)
	}
	return nil
}

// CancelResponse requests cancellation using llama.cpp's documented event.
func (s *Session) CancelResponse(ctx context.Context) error {
	return s.send(ctx, map[string]any{"type": "response.cancel"})
}

func (s *Session) send(ctx context.Context, event any) error {
	if s == nil || s.conn == nil {
		return errors.New("LFM3 realtime session is closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writeEvent(ctx, s.conn, event)
}

// Read receives one server event. Only one goroutine may call Read at a time.
func (s *Session) Read(ctx context.Context) (Event, error) {
	if s == nil || s.conn == nil {
		return Event{}, errors.New("LFM3 realtime session is closed")
	}
	event, err := readEvent(ctx, s.conn)
	if err != nil {
		return Event{}, err
	}
	if event.Type == "error" {
		return event, serverError(event)
	}
	return event, nil
}

// Close gracefully closes the WebSocket once.
func (s *Session) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		err = s.conn.Close(websocket.StatusNormalClosure, "LFM3 session stopped")
	})
	return err
}
