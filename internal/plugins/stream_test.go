package plugins

import (
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestStreamMediaSourcePrefersQuotedMedia(t *testing.T) {
	current := &staticMediaSource{}
	quoted := &staticMediaSource{}

	if got := streamMediaSource(command.Message{
		MediaSource: current,
		QuotedMedia: quoted,
	}); got != quoted {
		t.Fatal("streamMediaSource did not prefer quoted media")
	}

	if got := streamMediaSource(command.Message{MediaSource: current}); got != current {
		t.Fatal("streamMediaSource did not fall back to current media")
	}
}
