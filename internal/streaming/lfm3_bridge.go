package streaming

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/SafwanGanz/Sonicos/internal/streaming/lfm3"
	"github.com/purpshell/meowcaller"
)

const (
	lfm3SpeechRMS          = 0.018
	lfm3SpeechStartFrames  = 2
	lfm3SpeechEndSilence   = 14 // 840 ms at the call engine's 60 ms frame size.
	lfm3MaxTurnFrames      = 200
	lfm3PreRollFrames      = 3
	lfm3InputQueueCapacity = 128
)

type lfm3InputKind uint8

const (
	lfm3AppendAudio lfm3InputKind = iota
	lfm3CompleteTurn
	lfm3Interrupt
)

type lfm3InputEvent struct {
	kind lfm3InputKind
	pcm  []byte
}

type lfm3AICall struct {
	sessionMu     sync.RWMutex
	reconnectMu   sync.Mutex
	session       *lfm3.Session
	config        lfm3.Config
	cancel        context.CancelFunc
	input         chan lfm3InputEvent
	player        *meowcaller.Player
	output        *lfm3PCMSource
	responseAudio *lfm3ResponseAudioBuffer
	chatID        string
	once          sync.Once
	closed        atomic.Bool

	vadMu         sync.Mutex
	preRoll       [][]byte
	candidate     [][]byte
	speaking      bool
	silentFrames  int
	turnFrames    int
	responseLive  atomic.Bool
	queueFullOnce sync.Once
}

func connectLFM3VoiceSession(ctx context.Context, chatID string) (*lfm3AICall, error) {
	baseURL := strings.TrimSpace(os.Getenv("LFM3_BASE_URL"))
	if baseURL == "" {
		baseURL = lfm3.DefaultBaseURL
	}
	model := strings.TrimSpace(os.Getenv("LFM3_MODEL"))
	if model == "" {
		model = "LiquidAI/LFM3-Audio-2B-GGUF:Q4_K_M"
	}
	slog.Info("connecting Sonicos Voice to LFM3", "base_url", baseURL, "model", model)
	config := lfm3.Config{
		BaseURL:      baseURL,
		Model:        model,
		Instructions: lfm3SystemInstruction(chatID),
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, 15*time.Second)
	session, err := lfm3.Dial(dialCtx, config)
	dialCancel()
	if err != nil {
		return nil, err
	}
	if session.InputRate != meowcaller.SampleRate {
		_ = session.Close()
		return nil, fmt.Errorf("llama.cpp selected %d Hz input, but the WhatsApp call bridge supplies %d Hz", session.InputRate, meowcaller.SampleRate)
	}
	callCtx, cancel := context.WithCancel(context.Background())
	output := newLFM3PCMSource(session.OutputRate)
	call := &lfm3AICall{
		session:       session,
		config:        config,
		cancel:        cancel,
		input:         make(chan lfm3InputEvent, lfm3InputQueueCapacity),
		player:        meowcaller.NewPlayer(),
		output:        output,
		responseAudio: &lfm3ResponseAudioBuffer{},
		chatID:        chatID,
	}
	call.player.Play(output)
	go call.writeLoop(callCtx)
	go call.readLoop(callCtx)
	return call, nil
}

func lfm3SystemInstruction(chatID string) string {
	var prompt strings.Builder
	prompt.WriteString("You are Sonicos, a voice assistant created by Alchemist. Be warm, open-minded, attentive, and natural, like a friendly conversation. Keep spoken replies concise and emotionally appropriate. You may use mild casual swearing when it fits; never use slurs or targeted abuse. You are an AI assistant and should say so honestly if asked. Speak in the language the group is using. Use a feminine-sounding voice unless the user asks for a masculine-sounding voice.")
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		loc = time.FixedZone("Asia/Kolkata", 5*60*60+30*60)
	}
	fmt.Fprintf(&prompt, "\nCurrent local date and time: %s (Asia/Kolkata).", time.Now().In(loc).Format("Monday, 2 January 2006, 3:04:05 PM MST"))
	history := ai.Default().ConversationHistory(chatID)
	if len(history) == 0 {
		return prompt.String()
	}
	prompt.WriteString("\nRelevant recent local conversation context:")
	start := 0
	if len(history) > 8 {
		start = len(history) - 8
	}
	for _, turn := range history[start:] {
		role := "Group member"
		if turn.Role == "model" {
			role = "Sonicos"
		}
		text := strings.TrimSpace(turn.Text)
		if runes := []rune(text); len(runes) > 500 {
			text = string(runes[:500])
		}
		fmt.Fprintf(&prompt, "\n%s: %s", role, text)
	}
	return prompt.String()
}

// PushInput receives one decoded 16 kHz mono call frame and uses energy-based
// turn detection only; all speech remains audio and goes to LFM3 as PCM16.
func (s *lfm3AICall) PushInput(frame []float32) {
	if len(frame) == 0 {
		return
	}
	pcm := float32ToPCM16(frame)
	rms := frameRMS(frame)
	s.vadMu.Lock()
	defer s.vadMu.Unlock()
	if rms < lfm3SpeechRMS {
		if s.speaking {
			s.enqueue(lfm3InputEvent{kind: lfm3AppendAudio, pcm: pcm})
			s.silentFrames++
			s.turnFrames++
		} else {
			s.keepPreRoll(pcm)
			s.candidate = nil
		}
	} else if !s.speaking {
		s.candidate = append(s.candidate, pcm)
		if len(s.candidate) >= lfm3SpeechStartFrames {
			s.speaking = true
			if s.responseLive.Load() {
				s.enqueue(lfm3InputEvent{kind: lfm3Interrupt})
				s.output.Clear()
			}
			for _, buffered := range s.preRoll {
				s.enqueue(lfm3InputEvent{kind: lfm3AppendAudio, pcm: buffered})
			}
			for _, buffered := range s.candidate {
				s.enqueue(lfm3InputEvent{kind: lfm3AppendAudio, pcm: buffered})
			}
			s.turnFrames = len(s.preRoll) + len(s.candidate)
			s.preRoll = nil
			s.candidate = nil
			s.silentFrames = 0
		}
	} else {
		s.enqueue(lfm3InputEvent{kind: lfm3AppendAudio, pcm: pcm})
		s.silentFrames = 0
		s.turnFrames++
	}
	if s.speaking && (s.silentFrames >= lfm3SpeechEndSilence || s.turnFrames >= lfm3MaxTurnFrames) {
		s.enqueue(lfm3InputEvent{kind: lfm3CompleteTurn})
		s.responseLive.Store(true)
		s.speaking = false
		s.silentFrames = 0
		s.turnFrames = 0
		s.preRoll = nil
		s.candidate = nil
	}
}

func (s *lfm3AICall) keepPreRoll(pcm []byte) {
	s.preRoll = append(s.preRoll, pcm)
	if len(s.preRoll) > lfm3PreRollFrames {
		s.preRoll = s.preRoll[len(s.preRoll)-lfm3PreRollFrames:]
	}
}

func (s *lfm3AICall) enqueue(event lfm3InputEvent) {
	select {
	case s.input <- event:
	default:
		s.queueFullOnce.Do(func() {
			slog.Warn("LFM3 audio input queue is full; dropping stale call audio")
		})
	}
}

func (s *lfm3AICall) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-s.input:
			switch event.kind {
			case lfm3AppendAudio:
				current := s.currentSession()
				if err := current.AppendAudio(ctx, event.pcm); err != nil {
					failed := current
					next, reconnectErr := s.reconnect(ctx, failed)
					if reconnectErr != nil {
						s.fail("send audio and reconnect", reconnectErr)
						return
					}
					if err := next.AppendAudio(ctx, event.pcm); err != nil {
						s.fail("retry audio after reconnect", err)
						return
					}
				}
			case lfm3CompleteTurn:
				current := s.currentSession()
				if err := current.CompleteTurn(ctx); err != nil {
					failed := current
					if _, reconnectErr := s.reconnect(ctx, failed); reconnectErr != nil {
						s.fail("complete audio turn and reconnect", reconnectErr)
						return
					}
					slog.Warn("LFM3 turn was dropped during reconnect; listening for the next turn")
				}
			case lfm3Interrupt:
				current := s.currentSession()
				if err := current.CancelResponse(ctx); err != nil {
					failed := current
					if _, reconnectErr := s.reconnect(ctx, failed); reconnectErr != nil {
						s.fail("cancel response and reconnect", reconnectErr)
						return
					}
				}
				s.responseLive.Store(false)
				s.responseAudio.Cancel()
				s.output.Clear()
			}
		}
	}
}

func (s *lfm3AICall) readLoop(ctx context.Context) {
	for {
		current := s.currentSession()
		event, err := current.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				if _, reconnectErr := s.reconnect(ctx, current); reconnectErr != nil {
					s.fail("read response and reconnect", fmt.Errorf("%v; reconnect: %w", err, reconnectErr))
					return
				}
			}
			if ctx.Err() != nil {
				return
			}
			continue
		}
		switch event.Type {
		case "response.created":
			s.responseLive.Store(true)
			s.responseAudio.Begin()
		case "response.output_audio.delta":
			pcm, err := base64DecodeAudio(event.Delta)
			if err != nil {
				slog.Warn("invalid LFM3 output audio delta", "error", err)
				continue
			}
			s.responseAudio.Append(pcm)
		case "response.done":
			if pcm := s.responseAudio.Take(); len(pcm) > 0 {
				s.output.Push(pcm)
			}
			s.responseLive.Store(false)
		}
	}
}

func (s *lfm3AICall) currentSession() *lfm3.Session {
	s.sessionMu.RLock()
	defer s.sessionMu.RUnlock()
	return s.session
}

func (s *lfm3AICall) reconnect(ctx context.Context, failed *lfm3.Session) (*lfm3.Session, error) {
	s.reconnectMu.Lock()
	defer s.reconnectMu.Unlock()
	if current := s.currentSession(); current != failed {
		return current, nil
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 500 * time.Millisecond
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		next, err := lfm3.Dial(dialCtx, s.config)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		s.sessionMu.Lock()
		if s.closed.Load() || ctx.Err() != nil {
			s.sessionMu.Unlock()
			_ = next.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, context.Canceled
		}
		if s.session != failed {
			current := s.session
			s.sessionMu.Unlock()
			_ = next.Close()
			return current, nil
		}
		s.session = next
		s.sessionMu.Unlock()
		_ = failed.Close()
		s.responseAudio.Cancel()
		s.output.Clear()
		s.responseLive.Store(false)
		slog.Info("reconnected Sonicos LFM3 voice session")
		return next, nil
	}
	return nil, fmt.Errorf("LFM3 reconnect attempts exhausted: %w", lastErr)
}

func base64DecodeAudio(encoded string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(encoded)
}

// lfm3ResponseAudioBuffer assembles deltas before playout so the call player's
// 60 ms pull cadence does not turn generation gaps into chopped syllables.
type lfm3ResponseAudioBuffer struct {
	mu      sync.Mutex
	pcm     []byte
	discard bool
}

func (b *lfm3ResponseAudioBuffer) Begin() {
	b.mu.Lock()
	b.pcm = nil
	b.discard = false
	b.mu.Unlock()
}

func (b *lfm3ResponseAudioBuffer) Append(pcm []byte) {
	b.mu.Lock()
	if !b.discard {
		b.pcm = append(b.pcm, pcm...)
	}
	b.mu.Unlock()
}

func (b *lfm3ResponseAudioBuffer) Cancel() {
	b.mu.Lock()
	b.pcm = nil
	b.discard = true
	b.mu.Unlock()
}

func (b *lfm3ResponseAudioBuffer) Take() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.discard {
		b.discard = false
		return nil
	}
	pcm := append([]byte(nil), b.pcm...)
	b.pcm = nil
	return pcm
}

func (s *lfm3AICall) fail(operation string, err error) {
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
	}
	slog.Warn("Sonicos LFM3 voice bridge stopped", "operation", operation, "error", err)
	s.Close()
}

func (s *lfm3AICall) Close() {
	s.once.Do(func() {
		s.closed.Store(true)
		s.cancel()
		s.player.Stop()
		s.sessionMu.RLock()
		current := s.session
		s.sessionMu.RUnlock()
		_ = current.Close()
	})
}

func frameRMS(frame []float32) float64 {
	var sum float64
	for _, sample := range frame {
		sum += float64(sample) * float64(sample)
	}
	return math.Sqrt(sum / float64(len(frame)))
}

func float32ToPCM16(frame []float32) []byte {
	pcm := make([]byte, len(frame)*2)
	for i, sample := range frame {
		sample = float32(math.Max(-1, math.Min(1, float64(sample))))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(sample*32767)))
	}
	return pcm
}

type lfm3PCMSource struct {
	mu         sync.Mutex
	frames     chan []float32
	outputRate int
	input      []float32
	phase      float64
	pending    []float32
	oddByte    []byte
}

func newLFM3PCMSource(outputRate int) *lfm3PCMSource {
	if outputRate <= 0 {
		outputRate = 24000
	}
	return &lfm3PCMSource{frames: make(chan []float32, 512), outputRate: outputRate}
}

func (s *lfm3PCMSource) ReadFrame() ([]float32, error) {
	select {
	case frame := <-s.frames:
		return frame, nil
	default:
		return make([]float32, meowcaller.FrameSamples), nil
	}
}

func (s *lfm3PCMSource) Close() error { return nil }

func (s *lfm3PCMSource) Push(pcm []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.oddByte) > 0 {
		pcm = append(append([]byte(nil), s.oddByte[0]), pcm...)
		s.oddByte = nil
	}
	if len(pcm)%2 != 0 {
		s.oddByte = append(s.oddByte[:0], pcm[len(pcm)-1])
		pcm = pcm[:len(pcm)-1]
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		s.input = append(s.input, float32(int16(binary.LittleEndian.Uint16(pcm[i:i+2])))/32768)
	}
	step := float64(s.outputRate) / float64(meowcaller.SampleRate)
	for s.phase+1 < float64(len(s.input)) {
		left := int(s.phase)
		right := left + 1
		frac := float32(s.phase - float64(left))
		s.pending = append(s.pending, s.input[left]*(1-frac)+s.input[right]*frac)
		s.phase += step
	}
	consumed := int(s.phase)
	if consumed > 0 {
		if consumed > len(s.input) {
			consumed = len(s.input)
		}
		s.input = append(s.input[:0], s.input[consumed:]...)
		s.phase -= float64(consumed)
	}
	for len(s.pending) >= meowcaller.FrameSamples {
		frame := append([]float32(nil), s.pending[:meowcaller.FrameSamples]...)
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
		s.pending = s.pending[meowcaller.FrameSamples:]
	}
}

func (s *lfm3PCMSource) Clear() {
	s.mu.Lock()
	s.input = nil
	s.phase = 0
	s.pending = nil
	s.oddByte = nil
	for {
		select {
		case <-s.frames:
		default:
			s.mu.Unlock()
			return
		}
	}
}
