package ai

import (
	"context"
	"strings"
	"testing"
)

func TestUndocumentedShuttumaniOperationsDoNotUseLegacyProviders(t *testing.T) {
	mgr := NewManager()
	mgr.ApplyConfig(Settings{
		GeminiAPIKey:     "configured-gemini",
		GroqAPIKey:       "configured-groq",
		ElevenLabsAPIKey: "configured-elevenlabs",
	})

	if _, err := mgr.Ask(context.Background(), ChatRequest{Prompt: "hello"}); err == nil || !strings.Contains(err.Error(), "Shuttumani chat endpoint is not available") {
		t.Fatalf("expected documented-unavailable chat error, got %v", err)
	}
	if _, err := mgr.TranscribeAudio(context.Background(), []byte("audio"), "voice.ogg", ""); err == nil || !strings.Contains(err.Error(), "Shuttumani transcription endpoint is not available") {
		t.Fatalf("expected documented-unavailable transcription error, got %v", err)
	}

	calledLocalTTS := false
	res, err := mgr.SynthesizeTTS(context.Background(), TTSRequest{
		Text: "hello",
		EdgeFallback: func(context.Context, string, string) ([]byte, error) {
			calledLocalTTS = true
			return []byte("local-audio"), nil
		},
	})
	if err != nil || !calledLocalTTS || res.Provider != ProviderEdge || string(res.Audio) != "local-audio" {
		t.Fatalf("expected local Edge TTS without remote fallback, got result=%+v called=%t err=%v", res, calledLocalTTS, err)
	}
}

func TestAskResetStillClearsConversationWithoutCallingProvider(t *testing.T) {
	mgr := NewManager()
	mgr.appendHistory("chat1", "old question", "old answer")
	res, err := mgr.Ask(context.Background(), ChatRequest{ChatID: "chat1", Reset: true})
	if err != nil || res.Text != "Conversation context cleared." {
		t.Fatalf("expected reset confirmation, got result=%+v err=%v", res, err)
	}
	if history := mgr.snapshotHistory("chat1"); len(history) != 0 {
		t.Fatalf("expected cleared history, got %+v", history)
	}
}
