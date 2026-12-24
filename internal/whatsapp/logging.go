package whatsapp

import (
	"strings"

	"github.com/polymorfa/hypermeow/proto/waE2E"
)

const messageLogPreviewLimit = 120

func messageLogSummary(message *waE2E.Message) (string, string) {
	if text := extractText(message); text != "" {
		return "text", messageLogPreview(text)
	}
	if _, kind, _ := findMedia(message); kind != "" {
		return string(kind), "[" + string(kind) + " message]"
	}

	unwrapped := unwrapMessage(message, 0)
	if unwrapped == nil {
		return "unknown", "[unknown message]"
	}
	switch {
	case unwrapped.GetPollCreationMessage() != nil,
		unwrapped.GetPollCreationMessageV2() != nil,
		unwrapped.GetPollCreationMessageV3() != nil:
		return "poll", "[poll]"
	case unwrapped.GetPollUpdateMessage() != nil:
		return "poll vote", "[poll vote]"
	case unwrapped.GetReactionMessage() != nil,
		unwrapped.GetEncReactionMessage() != nil:
		return "reaction", "[reaction]"
	case unwrapped.GetLocationMessage() != nil,
		unwrapped.GetLiveLocationMessage() != nil:
		return "location", "[location]"
	case unwrapped.GetContactMessage() != nil,
		unwrapped.GetContactsArrayMessage() != nil:
		return "contact", "[contact]"
	default:
		return "message", "[non-text message]"
	}
}

func messageLogPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > messageLogPreviewLimit {
		return string(runes[:messageLogPreviewLimit]) + "…"
	}
	return text
}
