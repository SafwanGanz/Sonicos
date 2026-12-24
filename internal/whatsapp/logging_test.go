package whatsapp

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/polymorfa/hypermeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestMessageLogPreviewNormalizesAndBoundsText(t *testing.T) {
	input := "  first line\n\tsecond line " + strings.Repeat("🙂", messageLogPreviewLimit)
	got := messageLogPreview(input)

	if strings.ContainsAny(got, "\n\t") {
		t.Fatalf("preview should be a single line: %q", got)
	}
	if !strings.HasPrefix(got, "first line second line ") {
		t.Fatalf("preview did not normalize whitespace: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("preview is not valid UTF-8: %q", got)
	}
	if gotRunes := utf8.RuneCountInString(got); gotRunes > messageLogPreviewLimit+1 {
		t.Fatalf("preview has %d runes, limit is %d plus ellipsis", gotRunes, messageLogPreviewLimit)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncated preview to end with ellipsis: %q", got)
	}
}

func TestMessageLogSummaryUsesTextWhenPresent(t *testing.T) {
	message := &waE2E.Message{Conversation: proto.String("hello from WhatsApp")}
	kind, preview := messageLogSummary(message)
	if kind != "text" || preview != "hello from WhatsApp" {
		t.Fatalf("unexpected message summary: type=%q text=%q", kind, preview)
	}
}
