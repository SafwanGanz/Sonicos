package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	defaultGroqTTSModel     = "canopylabs/orpheus-v1-english"
	defaultGroqTTSVoice     = "troy"
	defaultGroqChatModel    = "llama-3.3-70b-versatile"
	defaultGroqVisionModel  = "meta-llama/llama-4-scout-17b-16e-instruct"
	defaultGroqWhisperModel = "whisper-large-v3-turbo"
)

// GroqVoices lists the six Orpheus V1 English voices on Groq.
var GroqVoices = []struct {
	Name   string
	Gender string
}{
	{"autumn", "Female"},
	{"diana", "Female"},
	{"hannah", "Female"},
	{"austin", "Male"},
	{"daniel", "Male"},
	{"troy", "Male"},
}

// ResolveGroqVoice maps a requested voice name to one of Groq's Orpheus voices.
func ResolveGroqVoice(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return defaultGroqTTSVoice, true
	}
	for _, v := range GroqVoices {
		if v.Name == trimmed {
			return v.Name, true
		}
	}
	return "", false
}

func formatGroqOrpheusInput(text, mood string) string {
	mood = strings.TrimSpace(strings.ToLower(mood))
	if mood == "" {
		return text
	}
	return fmt.Sprintf("[%s] %s", mood, text)
}

func (m *Manager) synthesizeGroqTTS(ctx context.Context, apiKey, text, voice, mood string) ([]byte, string, string, error) {
	resolvedVoice, ok := ResolveGroqVoice(voice)
	if !ok {
		resolvedVoice = defaultGroqTTSVoice
	}
	payload := map[string]string{
		"model":           defaultGroqTTSModel,
		"voice":           resolvedVoice,
		"input":           formatGroqOrpheusInput(text, mood),
		"response_format": "wav",
	}
	endpoint := strings.TrimRight(m.groqBase, "/") + "/audio/speech"
	audio, err := m.doPost(ctx, ProviderGroq, endpoint, map[string]string{
		"Authorization": "Bearer " + apiKey,
	}, payload)
	if err != nil {
		return nil, "", "", err
	}
	if len(audio) == 0 {
		return nil, "", "", fmt.Errorf("groq returned empty audio")
	}
	return audio, "wav", resolvedVoice, nil
}

func (m *Manager) askGroq(ctx context.Context, apiKey, model, systemPrompt string, history []ChatTurn, prompt string, img []byte, imgMIME string) (string, string, error) {
	model = strings.TrimSpace(model)
	if len(img) > 0 {
		if model == "" || !strings.Contains(strings.ToLower(model), "llama-4") {
			model = defaultGroqVisionModel
		}
	} else if model == "" || strings.HasPrefix(strings.ToLower(model), "gemini") {
		model = defaultGroqChatModel
	}

	messages := make([]map[string]any, 0, len(history)+2)
	messages = append(messages, map[string]any{
		"role":    "system",
		"content": systemPrompt,
	})
	for _, turn := range history {
		role := "user"
		if turn.Role == "model" {
			role = "assistant"
		}
		messages = append(messages, map[string]any{
			"role":    role,
			"content": turn.Text,
		})
	}

	if len(img) > 0 {
		mime := strings.TrimSpace(imgMIME)
		if mime == "" {
			mime = "image/jpeg"
		}
		dataURL := fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(img))
		messages = append(messages, map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": prompt},
				{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
			},
		})
	} else {
		messages = append(messages, map[string]any{
			"role":    "user",
			"content": prompt,
		})
	}

	payload := map[string]any{
		"model":       model,
		"messages":    messages,
		"temperature": 0.7,
		"max_tokens":  1200,
	}

	endpoint := strings.TrimRight(m.groqBase, "/") + "/chat/completions"
	respBytes, err := m.doPost(ctx, ProviderGroq, endpoint, map[string]string{
		"Authorization": "Bearer " + apiKey,
	}, payload)
	if err != nil {
		return "", "", err
	}

	var decoded struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &decoded); err != nil {
		return "", "", fmt.Errorf("groq decode chat response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return "", "", fmt.Errorf("groq returned no choices")
	}
	reply := strings.TrimSpace(decoded.Choices[0].Message.Content)
	if reply == "" {
		return "", "", fmt.Errorf("groq returned empty reply")
	}
	return reply, model, nil
}

// SetGroqBaseForTest overrides the Groq API base URL (intended for tests).
func (m *Manager) SetGroqBaseForTest(base string) {
	m.mu.Lock()
	m.groqBase = base
	m.mu.Unlock()
}

// TranscribeAudio transcribes audio bytes to text using Groq Whisper.
func (m *Manager) TranscribeAudio(ctx context.Context, audio []byte, filename, languageHint string) (string, error) {
	return "", fmt.Errorf("Shuttumani transcription endpoint is not available yet")
}
