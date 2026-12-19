package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

var photoEditOptions = []struct{ label, command string }{
	{"Enhance", "enhance"}, {"Before and after", "enhance compare"}, {"Grayscale", "grayscale"},
	{"Pixelate", "pixelate"}, {"Colour palette", "palette"},
}

type photoChoice struct {
	chat, requester string
	fromMe          bool
	source          command.MediaSource
	expires         time.Time
	timer           *time.Timer
}
type photoChoiceStore struct {
	sync.Mutex
	pending map[string]*photoChoice
}

var studioChoices = photoChoiceStore{pending: make(map[string]*photoChoice)}

func (s *photoChoiceStore) put(id string, choice *photoChoice) {
	if id == "" {
		return
	}
	s.Lock()
	defer s.Unlock()
	// Only keep download references. Bound memory and release them even when nobody votes.
	if prev := s.pending[id]; prev != nil {
		prev.timer.Stop()
	} else if len(s.pending) >= 512 {
		var oldest string
		for key, p := range s.pending {
			if oldest == "" || p.expires.Before(s.pending[oldest].expires) {
				oldest = key
			}
		}
		s.pending[oldest].timer.Stop()
		delete(s.pending, oldest)
	}
	s.pending[id] = choice
	choice.timer = time.AfterFunc(time.Until(choice.expires), func() {
		s.Lock()
		defer s.Unlock()
		if s.pending[id] == choice {
			delete(s.pending, id)
		}
	})
}

func sendStudioPoll(ctx context.Context, m command.Message, reply command.ReplyFunc) error {
	options := make([]string, 0, len(photoEditOptions))
	for _, edit := range photoEditOptions {
		options = append(options, edit.label)
	}
	choice := &photoChoice{chat: m.Chat, requester: playerID(m), fromMe: m.FromMe, source: m.QuotedMedia, expires: time.Now().Add(10 * time.Minute)}
	return reply(ctx, command.Reply{Poll: &command.PollReply{
		Name: "■ SONICOS // MEDIA STUDIO\nChoose a photo edit · 10 min", Options: options, SelectableCount: 1,
		OnSent: func(id string) { studioChoices.put(id, choice) },
	}})
}

func resolveStudioVote(_ context.Context, m command.Message, prefix string) (command.Message, bool, error) {
	vote := m.PollVote
	if vote == nil || len(vote.SelectedHashes) != 1 {
		return m, false, nil
	}
	studioChoices.Lock()
	defer studioChoices.Unlock()
	choice := studioChoices.pending[vote.PollMessageID]
	if choice == nil || choice.chat != m.Chat || time.Now().After(choice.expires) || !(choice.requester != "" && choice.requester == playerID(m) || choice.fromMe && m.FromMe) {
		return m, false, nil
	}
	for _, edit := range photoEditOptions {
		hash := sha256.Sum256([]byte(edit.label))
		if !bytes.Equal(hash[:], vote.SelectedHashes[0]) {
			continue
		}
		choice.timer.Stop()
		delete(studioChoices.pending, vote.PollMessageID)
		m.MediaSource = choice.source
		m.QuotedMedia = choice.source
		m.Text = prefix + "studio " + edit.command
		m.InteractionOption = strings.Fields(edit.command)[0]
		return m, true, nil
	}
	return m, false, nil
}
