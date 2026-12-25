package streaming

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/coder/websocket"
	"github.com/purpshell/meowcaller"
)

const geminiLiveEndpoint = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"

type liveAICall struct {
	ctx       context.Context
	conn      *websocket.Conn
	cancel    context.CancelFunc
	input     chan []byte
	player    *meowcaller.Player
	output    *livePCMSource
	once      sync.Once
	speakerMu sync.Mutex
	speaker   string
}

func connectVoiceSession(ctx context.Context) (*liveAICall, error) {
	key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if key == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY is not configured")
	}
	model := strings.TrimSpace(os.Getenv("GEMINI_LIVE_MODEL"))
	if model == "" {
		model = "gemini-live-1"
	}
	u, err := url.Parse(geminiLiveEndpoint)
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("key", key)
	u.RawQuery = query.Encode()
	conn, _, err := websocket.Dial(ctx, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("connect voice session: %w", err)
	}
	// Model audio messages can exceed coder/websocket's 32 KiB default limit.
	conn.SetReadLimit(8 << 20)
	setup := map[string]any{"setup": map[string]any{
		"model": "models/" + model,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig":       map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": "Aoede"}}},
		},
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": "You are Sonicos, a concise and helpful voice assistant joining a group conversation. Respond naturally in the language the speakers use. Keep answers brief and do not speak unless someone addresses you or asks a question."}}},
	}}
	if err := writeLiveJSON(ctx, conn, setup); err != nil {
		conn.CloseNow()
		return nil, fmt.Errorf("configure voice session: %w", err)
	}
	// The initial setup response must arrive before realtime audio is sent.
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			conn.CloseNow()
			return nil, fmt.Errorf("wait for voice session setup: %w", err)
		}
		var response map[string]json.RawMessage
		if err := json.Unmarshal(data, &response); err != nil {
			continue
		}
		if raw, ok := response["error"]; ok {
			conn.CloseNow()
			return nil, fmt.Errorf("voice session setup rejected: %s", string(raw))
		}
		if _, ok := response["setupComplete"]; ok {
			break
		}
	}

	liveCtx, cancel := context.WithCancel(context.Background())
	output := &livePCMSource{frames: make(chan []float32, 96)}
	session := &liveAICall{
		ctx: liveCtx, conn: conn, cancel: cancel, input: make(chan []byte, 32),
		player: meowcaller.NewPlayer(), output: output,
	}
	session.player.Play(output)
	go session.writeLoop(liveCtx)
	go session.readLoop(liveCtx)
	return session, nil
}

func (s *liveAICall) PushParticipant(jid string, frame []float32) {
	if jid == "" || len(frame) == 0 || s.ctx.Err() != nil || !speechLevel(frame) {
		return
	}
	s.speakerMu.Lock()
	if s.speaker == "" {
		s.speaker = jid
		slog.Info("Sonicos Voice speaker locked", "jid", jid)
	}
	selected := s.speaker == jid
	s.speakerMu.Unlock()
	if selected {
		s.PushInput(frame)
	}
}

func speechLevel(frame []float32) bool {
	var energy float64
	peak := float32(0)
	for _, sample := range frame {
		value := math.Abs(float64(sample))
		energy += value * value
		if float32(value) > peak {
			peak = float32(value)
		}
	}
	return math.Sqrt(energy/float64(len(frame))) >= 0.012 && peak >= 0.035
}

func writeLiveJSON(ctx context.Context, conn *websocket.Conn, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

func (s *liveAICall) PushInput(frame []float32) {
	if len(frame) == 0 {
		return
	}
	pcm := make([]byte, len(frame)*2)
	for i, sample := range frame {
		sample = float32(math.Max(-1, math.Min(1, float64(sample))))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(sample*32767)))
	}
	select {
	case s.input <- pcm:
	default:
		// Drop stale audio rather than building latency when the network is slow.
	}
}

func (s *liveAICall) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case pcm := <-s.input:
			msg := map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{
				"data": base64.StdEncoding.EncodeToString(pcm), "mimeType": "audio/pcm;rate=16000",
			}}}
			if err := writeLiveJSON(ctx, s.conn, msg); err != nil {
				if ctx.Err() == nil {
					slog.Warn("Sonicos Voice audio send stopped", "error", err)
					s.fail()
				}
				return
			}
		}
	}
}

func (s *liveAICall) LockedSpeaker() string {
	s.speakerMu.Lock()
	defer s.speakerMu.Unlock()
	return s.speaker
}

func (s *liveAICall) readLoop(ctx context.Context) {
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Sonicos Voice receive stopped", "error", err)
				s.fail()
			}
			return
		}
		var msg struct {
			ServerContent struct {
				ModelTurn struct {
					Parts []struct {
						InlineData struct {
							Data string `json:"data"`
							MIME string `json:"mimeType"`
						} `json:"inlineData"`
					} `json:"parts"`
				} `json:"modelTurn"`
			} `json:"serverContent"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		for _, part := range msg.ServerContent.ModelTurn.Parts {
			if part.InlineData.Data == "" || !strings.HasPrefix(strings.ToLower(part.InlineData.MIME), "audio/") {
				continue
			}
			pcm, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
			if err != nil {
				continue
			}
			s.output.Push(pcm)
		}
	}
}

func (s *liveAICall) fail() {
	mu.Lock()
	call := active
	if aiCall == s {
		aiCall = nil
		if player == s.player {
			player = nil
		}
	} else {
		call = nil
	}
	mu.Unlock()
	if call != nil {
		call.Receive(nil)
		call.OnParticipantAudio(nil)
	}
	s.Close()
}

func (s *liveAICall) Close() {
	s.once.Do(func() {
		s.cancel()
		s.player.Stop()
		_ = s.conn.Close(websocket.StatusNormalClosure, "AI call stopped")
	})
}

type livePCMSource struct{ frames chan []float32 }

func (s *livePCMSource) ReadFrame() ([]float32, error) {
	select {
	case frame := <-s.frames:
		return frame, nil
	default:
		return make([]float32, meowcaller.FrameSamples), nil
	}
}

func (s *livePCMSource) Close() error { return nil }

func (s *livePCMSource) Push(pcm []byte) {
	// The live model emits signed 16-bit mono PCM at 24 kHz. Linear interpolation
	// downsamples to the call engine's 16 kHz mono format, then frames it at 60 ms.
	if len(pcm) < 4 {
		return
	}
	count := len(pcm) / 2
	samples := make([]float32, count)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768
	}
	resampled := make([]float32, count*2/3)
	for i := range resampled {
		pos := float64(i) * 1.5
		left := int(pos)
		right := left + 1
		if right >= len(samples) {
			right = len(samples) - 1
		}
		frac := float32(pos - float64(left))
		resampled[i] = samples[left]*(1-frac) + samples[right]*frac
	}
	for len(resampled) >= meowcaller.FrameSamples {
		frame := append([]float32(nil), resampled[:meowcaller.FrameSamples]...)
		select {
		case s.frames <- frame:
		default:
			select {
			case <-s.frames:
			default:
			}
			select {
			case s.frames <- frame:
			default:
			}
		}
		resampled = resampled[meowcaller.FrameSamples:]
	}
}
