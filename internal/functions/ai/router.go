package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
)

const (
	ProviderAuto       = "auto"
	ProviderGemini     = "gemini"
	ProviderGroq       = "groq"
	ProviderElevenLabs = "elevenlabs"
	ProviderEdge       = "edge"

	botSettingTTSProvider   = "ai_tts_provider"
	botSettingTTSVoice      = "ai_tts_voice"
	botSettingChatProvider  = "ai_chat_provider"
	botSettingChatModel     = "ai_chat_model"
	botSettingGeminiKey     = "ai_gemini_key"
	botSettingGroqKey       = "ai_groq_key"
	botSettingElevenLabsKey = "ai_elevenlabs_key"

	defaultSystemPrompt = "You are Sonicos, a concise, helpful WhatsApp assistant. Keep answers clear, accurate, and formatted cleanly for mobile chat."
	maxHistoryTurns     = 10
	maxHistoryChats     = 500
	historyTTL          = 30 * time.Minute
	rateLimitCooldown   = 2 * time.Minute
	maxHTTPReplyBytes   = 32 << 20
)

// Settings holds runtime provider configuration and API keys.
type Settings struct {
	GeminiAPIKey     string
	GroqAPIKey       string
	ElevenLabsAPIKey string
	TTSProvider      string
	TTSVoice         string
	AIProvider       string
	AIModel          string
}

// PublicStatus exposes non-secret AI/TTS configuration for dashboard and chat status.
type PublicStatus struct {
	TTSProvider          string `json:"tts_provider"`
	TTSVoice             string `json:"tts_voice"`
	AIProvider           string `json:"ai_provider"`
	AIModel              string `json:"ai_model"`
	GeminiConfigured     bool   `json:"gemini_configured"`
	GroqConfigured       bool   `json:"groq_configured"`
	ElevenLabsConfigured bool   `json:"elevenlabs_configured"`
}

// TTSRequest describes a speech synthesis request routed across configured providers.
type TTSRequest struct {
	Text         string
	Voice        string
	Mood         string
	Provider     string
	EdgeFallback func(ctx context.Context, text, voice string) ([]byte, error)
}

// TTSResult carries generated audio bytes and metadata.
type TTSResult struct {
	Audio    []byte
	Format   string // "wav" or "mp3"
	Provider string
	Voice    string
}

// ChatRequest describes an AI chat or vision prompt.
type ChatRequest struct {
	ChatID       string
	Prompt       string
	SystemPrompt string
	ImageData    []byte
	ImageMIME    string
	Provider     string
	Model        string
	Reset        bool
}

// ChatResult holds an AI response and provider attribution.
type ChatResult struct {
	Text     string
	Provider string
	Model    string
}

// ChatTurn represents one user or model turn in conversation memory.
type ChatTurn struct {
	Role string
	Text string
}

type chatSession struct {
	turns     []ChatTurn
	updatedAt time.Time
}

type providerError struct {
	provider   string
	statusCode int
	message    string
}

func (e *providerError) Error() string {
	return fmt.Sprintf("%s (HTTP %d): %s", e.provider, e.statusCode, e.message)
}

func (e *providerError) rateLimited() bool {
	return e.statusCode == http.StatusTooManyRequests
}

// Manager coordinates AI/TTS providers, rate-limit cooldowns, and chat memory.
type Manager struct {
	mu          sync.RWMutex
	cfg         Settings
	cooldowns   map[string]time.Time
	httpClient  *http.Client
	geminiBase  string
	groqBase    string
	elevenBase  string
	historyMu   sync.Mutex
	chatHistory map[string]chatSession
	now         func() time.Time
}

var defaultManager = NewManager()

// NewManager constructs an isolated AI/TTS manager with default API endpoints.
func NewManager() *Manager {
	return &Manager{
		cfg: Settings{
			TTSProvider: ProviderAuto,
			AIProvider:  ProviderAuto,
		},
		cooldowns:   make(map[string]time.Time),
		httpClient:  &http.Client{Timeout: 60 * time.Second},
		geminiBase:  "https://generativelanguage.googleapis.com/v1beta/models",
		groqBase:    "https://api.groq.com/openai/v1",
		elevenBase:  "https://api.elevenlabs.io/v1",
		chatHistory: make(map[string]chatSession),
		now:         time.Now,
	}
}

// Default returns the shared global AI/TTS manager.
func Default() *Manager { return defaultManager }

// Configure applies startup environment configuration onto the default manager.
func Configure(cfg config.Config) {
	defaultManager.ApplyConfig(Settings{
		GeminiAPIKey:     cfg.GeminiAPIKey,
		GroqAPIKey:       cfg.GroqAPIKey,
		ElevenLabsAPIKey: cfg.ElevenLabsAPIKey,
		TTSProvider:      cfg.TTSProvider,
		TTSVoice:         cfg.TTSVoice,
		AIProvider:       cfg.AIProvider,
		AIModel:          cfg.AIModel,
	})
}

// ApplyConfig updates non-empty settings on the manager.
func (m *Manager) ApplyConfig(s Settings) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k := strings.TrimSpace(s.GeminiAPIKey); k != "" {
		m.cfg.GeminiAPIKey = k
		delete(m.cooldowns, "tts:"+ProviderGemini)
		delete(m.cooldowns, "chat:"+ProviderGemini)
	}
	if k := strings.TrimSpace(s.GroqAPIKey); k != "" {
		m.cfg.GroqAPIKey = k
		delete(m.cooldowns, "tts:"+ProviderGroq)
		delete(m.cooldowns, "chat:"+ProviderGroq)
	}
	if k := strings.TrimSpace(s.ElevenLabsAPIKey); k != "" {
		m.cfg.ElevenLabsAPIKey = k
		delete(m.cooldowns, "tts:"+ProviderElevenLabs)
	}
	if p := NormalizeTTSProvider(s.TTSProvider); p != "" {
		m.cfg.TTSProvider = p
	}
	if v := strings.TrimSpace(s.TTSVoice); v != "" {
		m.cfg.TTSVoice = v
	}
	if p := NormalizeAIProvider(s.AIProvider); p != "" {
		m.cfg.AIProvider = p
	}
	if mod := strings.TrimSpace(s.AIModel); mod != "" {
		m.cfg.AIModel = mod
	}
}

// LoadFromStore overlays persisted bot settings from SQLStore on top of env config.
func LoadFromStore(ctx context.Context, store command.ModerationStore) {
	defaultManager.LoadFromStore(ctx, store)
}

// LoadFromStore overlays persisted bot settings from store.
func (m *Manager) LoadFromStore(ctx context.Context, store command.ModerationStore) {
	if store == nil {
		return
	}
	readSetting := func(key string) string {
		val, ok, err := store.GetBotSetting(ctx, key)
		if err != nil || !ok {
			return ""
		}
		return strings.TrimSpace(val)
	}
	m.ApplyConfig(Settings{
		GeminiAPIKey:     readSetting(botSettingGeminiKey),
		GroqAPIKey:       readSetting(botSettingGroqKey),
		ElevenLabsAPIKey: readSetting(botSettingElevenLabsKey),
		TTSProvider:      readSetting(botSettingTTSProvider),
		TTSVoice:         readSetting(botSettingTTSVoice),
		AIProvider:       readSetting(botSettingChatProvider),
		AIModel:          readSetting(botSettingChatModel),
	})
}

// SetTTSProvider updates and optionally persists the active TTS provider.
func (m *Manager) SetTTSProvider(ctx context.Context, store command.ModerationStore, provider string) (string, error) {
	norm := NormalizeTTSProvider(provider)
	if norm == "" {
		return "", fmt.Errorf("unknown TTS provider %q (use auto, gemini, groq, elevenlabs, or edge)", provider)
	}
	if store != nil {
		if err := store.SetBotSetting(ctx, botSettingTTSProvider, norm); err != nil {
			return "", err
		}
	}
	m.mu.Lock()
	m.cfg.TTSProvider = norm
	m.mu.Unlock()
	return norm, nil
}

// SetTTSVoice updates and optionally persists the default TTS voice.
func (m *Manager) SetTTSVoice(ctx context.Context, store command.ModerationStore, voice string) error {
	voice = strings.TrimSpace(voice)
	if store != nil {
		if err := store.SetBotSetting(ctx, botSettingTTSVoice, voice); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.cfg.TTSVoice = voice
	m.mu.Unlock()
	return nil
}

// SetAIProvider updates and optionally persists the active AI chat provider.
func (m *Manager) SetAIProvider(ctx context.Context, store command.ModerationStore, provider string) (string, error) {
	norm := NormalizeAIProvider(provider)
	if norm == "" {
		return "", fmt.Errorf("unknown AI provider %q (use auto, gemini, or groq)", provider)
	}
	if store != nil {
		if err := store.SetBotSetting(ctx, botSettingChatProvider, norm); err != nil {
			return "", err
		}
	}
	m.mu.Lock()
	m.cfg.AIProvider = norm
	m.mu.Unlock()
	return norm, nil
}

// SetAIModel updates and optionally persists the active AI model override.
func (m *Manager) SetAIModel(ctx context.Context, store command.ModerationStore, model string) error {
	model = strings.TrimSpace(model)
	if store != nil {
		if err := store.SetBotSetting(ctx, botSettingChatModel, model); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.cfg.AIModel = model
	m.mu.Unlock()
	return nil
}

// SetAPIKey updates and persists a provider API key without exposing it via Status.
func (m *Manager) SetAPIKey(ctx context.Context, store command.ModerationStore, provider, key string) error {
	key = strings.TrimSpace(key)
	var settingKey string
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderGemini:
		settingKey = botSettingGeminiKey
	case ProviderGroq:
		settingKey = botSettingGroqKey
	case ProviderElevenLabs, "eleven", "11labs":
		settingKey = botSettingElevenLabsKey
	default:
		return fmt.Errorf("unknown provider %q", provider)
	}
	if store != nil {
		if err := store.SetBotSetting(ctx, settingKey, key); err != nil {
			return err
		}
	}
	m.mu.Lock()
	switch settingKey {
	case botSettingGeminiKey:
		m.cfg.GeminiAPIKey = key
		delete(m.cooldowns, "tts:"+ProviderGemini)
		delete(m.cooldowns, "chat:"+ProviderGemini)
	case botSettingGroqKey:
		m.cfg.GroqAPIKey = key
		delete(m.cooldowns, "tts:"+ProviderGroq)
		delete(m.cooldowns, "chat:"+ProviderGroq)
	case botSettingElevenLabsKey:
		m.cfg.ElevenLabsAPIKey = key
		delete(m.cooldowns, "tts:"+ProviderElevenLabs)
	}
	m.mu.Unlock()
	return nil
}

// Status returns non-secret provider readiness and defaults.
func (m *Manager) Status() PublicStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ttsProv := m.cfg.TTSProvider
	if ttsProv == "" {
		ttsProv = ProviderAuto
	}
	aiProv := m.cfg.AIProvider
	if aiProv == "" {
		aiProv = ProviderAuto
	}
	return PublicStatus{
		TTSProvider:          ttsProv,
		TTSVoice:             m.cfg.TTSVoice,
		AIProvider:           aiProv,
		AIModel:              m.cfg.AIModel,
		GeminiConfigured:     m.cfg.GeminiAPIKey != "",
		GroqConfigured:       m.cfg.GroqAPIKey != "",
		ElevenLabsConfigured: m.cfg.ElevenLabsAPIKey != "",
	}
}

// NormalizeTTSProvider canonicalizes a TTS provider name or alias.
func NormalizeTTSProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return ProviderAuto
	case "gemini", "google":
		return ProviderGemini
	case "groq", "orpheus":
		return ProviderGroq
	case "elevenlabs", "eleven", "11labs":
		return ProviderElevenLabs
	case "edge", "edgetts", "edge-tts":
		return ProviderEdge
	default:
		return ""
	}
}

// NormalizeAIProvider canonicalizes an AI chat provider name.
func NormalizeAIProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return ProviderAuto
	case "gemini", "google":
		return ProviderGemini
	case "groq", "llama":
		return ProviderGroq
	default:
		return ""
	}
}

// SynthesizeTTS routes a speech synthesis request through configured providers with automatic fallback.
func SynthesizeTTS(ctx context.Context, req TTSRequest) (TTSResult, error) {
	return defaultManager.SynthesizeTTS(ctx, req)
}

// SynthesizeTTS synthesizes speech on this manager.
func (m *Manager) SynthesizeTTS(ctx context.Context, req TTSRequest) (TTSResult, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return TTSResult{}, errors.New("tts text is required")
	}

	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	pref := NormalizeTTSProvider(req.Provider)
	if pref == "" {
		pref = NormalizeTTSProvider(cfg.TTSProvider)
	}
	if pref == "" {
		pref = ProviderAuto
	}

	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = strings.TrimSpace(cfg.TTSVoice)
	}
	mood := strings.TrimSpace(req.Mood)

	order := ttsOrder(pref)
	var errs []string
	for _, prov := range order {
		if prov == ProviderEdge {
			if req.EdgeFallback == nil {
				continue
			}
			data, err := req.EdgeFallback(ctx, text, voice)
			if err != nil {
				errs = append(errs, fmt.Sprintf("edge: %v", err))
				continue
			}
			return TTSResult{Audio: data, Format: "mp3", Provider: ProviderEdge, Voice: voice}, nil
		}

		if m.isCoolingDown("tts:" + prov) {
			continue
		}

		var (
			audio   []byte
			format  string
			usedV   string
			callErr error
		)
		switch prov {
		case ProviderGemini:
			if cfg.GeminiAPIKey == "" {
				continue
			}
			audio, format, usedV, callErr = m.synthesizeGeminiTTS(ctx, cfg.GeminiAPIKey, text, voice, mood)
		case ProviderGroq:
			if cfg.GroqAPIKey == "" {
				continue
			}
			audio, format, usedV, callErr = m.synthesizeGroqTTS(ctx, cfg.GroqAPIKey, text, voice, mood)
		case ProviderElevenLabs:
			if cfg.ElevenLabsAPIKey == "" {
				continue
			}
			audio, format, usedV, callErr = m.synthesizeElevenLabsTTS(ctx, cfg.ElevenLabsAPIKey, text, voice)
		}
		if callErr == nil {
			return TTSResult{Audio: audio, Format: format, Provider: prov, Voice: usedV}, nil
		}
		var pErr *providerError
		if errors.As(callErr, &pErr) && pErr.rateLimited() {
			m.markCooldown("tts:" + prov)
		}
		errs = append(errs, callErr.Error())
	}

	if len(errs) == 0 {
		return TTSResult{}, errors.New("no TTS provider is configured or available")
	}
	return TTSResult{}, errors.New(strings.Join(errs, "; "))
}

func ttsOrder(pref string) []string {
	switch pref {
	case ProviderGemini:
		return []string{ProviderGemini, ProviderEdge}
	case ProviderGroq:
		return []string{ProviderGroq, ProviderEdge}
	case ProviderElevenLabs:
		return []string{ProviderElevenLabs, ProviderEdge}
	case ProviderEdge:
		return []string{ProviderEdge}
	default:
		return []string{ProviderGemini, ProviderGroq, ProviderElevenLabs, ProviderEdge}
	}
}

// Ask sends a prompt (and optional image) through configured AI providers with per-chat memory.
func Ask(ctx context.Context, req ChatRequest) (ChatResult, error) {
	return defaultManager.Ask(ctx, req)
}

// Ask executes an AI chat/vision request on this manager.
func (m *Manager) Ask(ctx context.Context, req ChatRequest) (ChatResult, error) {
	if req.Reset && req.ChatID != "" {
		m.ResetChat(req.ChatID)
		if strings.TrimSpace(req.Prompt) == "" && len(req.ImageData) == 0 {
			return ChatResult{Text: "Conversation context cleared."}, nil
		}
	}

	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" && len(req.ImageData) == 0 {
		return ChatResult{}, errors.New("prompt or image is required")
	}
	if prompt == "" {
		prompt = "Describe and explain this image clearly."
	}

	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	pref := NormalizeAIProvider(req.Provider)
	if pref == "" {
		pref = NormalizeAIProvider(cfg.AIProvider)
	}
	if pref == "" {
		pref = ProviderAuto
	}

	sysPrompt := strings.TrimSpace(req.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = defaultSystemPrompt
	}

	var history []ChatTurn
	if req.ChatID != "" {
		history = m.snapshotHistory(req.ChatID)
	}

	order := []string{ProviderGemini, ProviderGroq}
	if pref == ProviderGroq {
		order = []string{ProviderGroq, ProviderGemini}
	}

	var errs []string
	for _, prov := range order {
		if m.isCoolingDown("chat:" + prov) {
			continue
		}
		var (
			replyText string
			usedModel string
			callErr   error
		)
		modelOverride := strings.TrimSpace(req.Model)
		if modelOverride == "" {
			modelOverride = strings.TrimSpace(cfg.AIModel)
		}

		switch prov {
		case ProviderGemini:
			if cfg.GeminiAPIKey == "" {
				continue
			}
			replyText, usedModel, callErr = m.askGemini(ctx, cfg.GeminiAPIKey, modelOverride, sysPrompt, history, prompt, req.ImageData, req.ImageMIME)
		case ProviderGroq:
			if cfg.GroqAPIKey == "" {
				continue
			}
			replyText, usedModel, callErr = m.askGroq(ctx, cfg.GroqAPIKey, modelOverride, sysPrompt, history, prompt, req.ImageData, req.ImageMIME)
		}
		if callErr == nil {
			if req.ChatID != "" {
				m.appendHistory(req.ChatID, prompt, replyText)
			}
			return ChatResult{Text: replyText, Provider: prov, Model: usedModel}, nil
		}
		var pErr *providerError
		if errors.As(callErr, &pErr) && pErr.rateLimited() {
			m.markCooldown("chat:" + prov)
		}
		errs = append(errs, callErr.Error())
	}

	if len(errs) == 0 {
		return ChatResult{}, errors.New("no AI API key configured (set GEMINI_API_KEY or GROQ_API_KEY)")
	}
	return ChatResult{}, errors.New(strings.Join(errs, "; "))
}

// ResetChat clears conversation memory for chatID.
func (m *Manager) ResetChat(chatID string) {
	if strings.TrimSpace(chatID) == "" {
		return
	}
	m.historyMu.Lock()
	delete(m.chatHistory, chatID)
	m.historyMu.Unlock()
}

// ConversationHistory returns the active local conversation cache for chatID.
// The cache expires after historyTTL and is bounded by maxHistoryTurns.
func (m *Manager) ConversationHistory(chatID string) []ChatTurn {
	if m == nil || strings.TrimSpace(chatID) == "" {
		return nil
	}
	return m.snapshotHistory(chatID)
}

// RememberExchange adds one completed exchange to the local conversation cache.
func (m *Manager) RememberExchange(chatID, userText, modelText string) {
	if m == nil || strings.TrimSpace(chatID) == "" ||
		strings.TrimSpace(userText) == "" || strings.TrimSpace(modelText) == "" {
		return
	}
	m.appendHistory(chatID, strings.TrimSpace(userText), strings.TrimSpace(modelText))
}

func (m *Manager) snapshotHistory(chatID string) []ChatTurn {
	now := m.now()
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	sess, ok := m.chatHistory[chatID]
	if !ok {
		return nil
	}
	if now.Sub(sess.updatedAt) > historyTTL {
		delete(m.chatHistory, chatID)
		return nil
	}
	out := make([]ChatTurn, len(sess.turns))
	copy(out, sess.turns)
	return out
}

func (m *Manager) appendHistory(chatID, userText, modelText string) {
	now := m.now()
	m.historyMu.Lock()
	defer m.historyMu.Unlock()

	if len(m.chatHistory) >= maxHistoryChats {
		for k, v := range m.chatHistory {
			if now.Sub(v.updatedAt) > historyTTL {
				delete(m.chatHistory, k)
			}
		}
		if len(m.chatHistory) >= maxHistoryChats {
			clear(m.chatHistory)
		}
	}

	sess := m.chatHistory[chatID]
	sess.turns = append(sess.turns,
		ChatTurn{Role: "user", Text: userText},
		ChatTurn{Role: "model", Text: modelText},
	)
	maxMsgs := maxHistoryTurns * 2
	if len(sess.turns) > maxMsgs {
		sess.turns = append([]ChatTurn(nil), sess.turns[len(sess.turns)-maxMsgs:]...)
	}
	sess.updatedAt = now
	m.chatHistory[chatID] = sess
}

func (m *Manager) isCoolingDown(key string) bool {
	now := m.now()
	m.mu.RLock()
	until, ok := m.cooldowns[key]
	m.mu.RUnlock()
	return ok && now.Before(until)
}

func (m *Manager) markCooldown(key string) {
	m.mu.Lock()
	if m.cooldowns == nil {
		m.cooldowns = make(map[string]time.Time)
	}
	m.cooldowns[key] = m.now().Add(rateLimitCooldown)
	m.mu.Unlock()
}

func (m *Manager) doPost(ctx context.Context, provider, url string, headers map[string]string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%s marshal request: %w", provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s build request: %w", provider, err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", provider, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPReplyBytes))
	if err != nil {
		return nil, fmt.Errorf("%s read response: %w", provider, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, &providerError{provider: provider, statusCode: resp.StatusCode, message: msg}
	}
	return respBytes, nil
}
