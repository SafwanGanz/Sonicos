package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/streaming"
	"github.com/polymorfa/hypermeow/types"
)

func init() {
	command.Register(command.Command{
		Name:        "stream",
		Aliases:     []string{"join"},
		Category:    "Media & Stickers",
		Description: "Stream a quoted song, speak text, or call a number into the group voice call (admins)",
		Handler:     streamAudio,
	})
	command.Register(command.Command{
		Name:        "end",
		Aliases:     []string{"endcall"},
		Category:    "Media & Stickers",
		Description: "End the active voice call and leave the group voice chat (admins)",
		Handler:     endCall,
	})
}

// endCall hangs up the call the bot is in and leaves the group voice chat.
func endCall(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); err != nil || !ok {
		return err
	}
	if !streaming.Active() {
		return reply(ctx, command.Reply{Text: "No active voice call to end."})
	}
	if err := streaming.End(ctx); err != nil {
		slog.Error("end call failed", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't end the call: %v", err)})
	}
	return reply(ctx, command.Reply{Text: "Ended the call and left the voice chat."})
}

func streamAudio(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	slog.Info("stream command received", "chat", msg.Chat, "sender", msg.Sender, "has_media", streamMediaSource(msg) != nil, "args", args)
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); err != nil || !ok {
		return err
	}

	var (
		wavPath  string
		number   string
		textMode bool
	)

	switch {
	case len(args) > 0 && looksLikePhone(args[0]):
		number = args[0]
		var err error
		wavPath, err = mediaToWAV(ctx, msg, reply)
		if err != nil {
			return err
		}
	case len(args) > 0:
		textMode = true
		parsed := parseTTSInput(args, msg.QuotedText)
		if strings.TrimSpace(parsed.Text) == "" {
			return reply(ctx, command.Reply{Text: "Provide text to speak or quote an audio/video message to stream."})
		}
		data, err := streaming.TextToSpeechWithOptions(ctx, parsed.Text, parsed.Voice, parsed.Mood, parsed.Provider)
		if err != nil {
			slog.Error("tts failed", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't generate speech from that text."})
		}
		wavPath, err = streaming.ConvertToWAV(ctx, data)
		if err != nil {
			slog.Error("tts convert failed", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't prepare the speech for streaming."})
		}
	default:
		var err error
		wavPath, err = mediaToWAV(ctx, msg, reply)
		if err != nil {
			return err
		}
	}
	defer os.Remove(wavPath)

	if number != "" {
		if err := streaming.StreamNumber(ctx, number, wavPath); err != nil {
			slog.Error("stream number failed", "chat", msg.Chat, "number", number, "error", err)
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't call %s: %v", number, err)})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Called %s and started streaming.", number)})
	}

	groupJID, err := types.ParseJID(msg.Chat)
	if err != nil || groupJID.IsEmpty() {
		return reply(ctx, command.Reply{Text: "Couldn't resolve this group."})
	}

	info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
	if err != nil {
		slog.Error("stream roster lookup failed", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't read the group member list."})
	}
	targets := make([]string, 0, len(info.Participants))
	for _, p := range info.Participants {
		if p.JID == "" || p.JID == info.BotJID || p.JID == info.BotLID {
			continue
		}
		targets = append(targets, p.JID)
	}
	if len(targets) == 0 {
		return reply(ctx, command.Reply{Text: "No other members to call in this group."})
	}

	wasActive := streaming.Active()
	if err := streaming.Stream(ctx, groupJID, targets, wavPath); err != nil {
		slog.Error("stream start failed", "chat", msg.Chat, "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't start the group call: %v", err)})
	}

	if textMode {
		if wasActive {
			return reply(ctx, command.Reply{Text: "Unmuted and started speaking in the voice chat."})
		}
		return reply(ctx, command.Reply{Text: "Started speaking in the group call."})
	}
	if wasActive {
		return reply(ctx, command.Reply{Text: "Unmuted and started streaming into the voice chat."})
	}
	return reply(ctx, command.Reply{Text: "Started streaming into the group call."})
}

// mediaToWAV downloads the replied-to audio and converts it to WAV, replying with
// a user-facing error and returning a non-nil error on failure.
func mediaToWAV(ctx context.Context, msg command.Message, reply command.ReplyFunc) (string, error) {
	src := streamMediaSource(msg)
	if src == nil {
		return "", reply(ctx, command.Reply{Text: fmt.Sprintf("Reply to a song/audio, or send %sstream <text> to speak, or %sstream <number> to call.", botPrefix(), botPrefix())})
	}
	attachment, err := src.Download(ctx)
	if err != nil {
		slog.Error("stream download failed", "chat", msg.Chat, "error", err)
		return "", reply(ctx, command.Reply{Text: "Couldn't download that audio."})
	}
	wavPath, err := streaming.ConvertToWAV(ctx, attachment.Data)
	if err != nil {
		slog.Error("stream convert failed", "chat", msg.Chat, "error", err)
		return "", reply(ctx, command.Reply{Text: "Couldn't prepare that audio for streaming."})
	}
	return wavPath, nil
}

func streamMediaSource(msg command.Message) command.MediaSource {
	if msg.QuotedMedia != nil {
		return msg.QuotedMedia
	}
	return msg.MediaSource
}

func looksLikePhone(s string) bool {
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits++
		} else if r != '+' && r != '-' && r != ' ' {
			return false
		}
	}
	return digits >= 6
}
