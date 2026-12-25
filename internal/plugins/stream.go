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
		Description: "Stream replied audio, YouTube songs, or spoken text into the group voice call",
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
	activeCall := streaming.Active()
	if activeCall {
		if len(args) > 0 && looksLikePhone(args[0]) {
			return reply(ctx, command.Reply{Text: streaming.BusyMessage()})
		}
		groupJID, err := types.ParseJID(msg.Chat)
		if err != nil || groupJID.IsEmpty() {
			return reply(ctx, command.Reply{Text: "Couldn't resolve this group."})
		}
		if !streaming.ActiveForGroup(groupJID) {
			return reply(ctx, command.Reply{Text: streaming.BusyMessage()})
		}
		if !streaming.CanControl(msg.Sender) {
			if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); err != nil || !ok {
				return err
			}
			if !streaming.TakeControl(msg.Sender) {
				return reply(ctx, command.Reply{Text: streaming.BusyMessage()})
			}
		}
	} else if _, ok, err := requireGroupAdmin(ctx, msg, reply, true); err != nil || !ok {
		return err
	}

	var (
		groupJID      types.JID
		hadActiveCall bool
	)
	if len(args) == 0 || !looksLikePhone(args[0]) {
		var err error
		groupJID, err = types.ParseJID(msg.Chat)
		if err != nil || groupJID.IsEmpty() {
			return reply(ctx, command.Reply{Text: "Couldn't resolve this group."})
		}
		hadActiveCall = streaming.ActiveForGroup(groupJID)
	}

	var (
		wavPath  string
		number   string
		textMode bool
		track    streamTrackInfo
	)

	switch {
	case isStreamSongRequest(args):
		query, directURL := parseStreamSongRequest(args)
		var err error
		wavPath, track, err = prepareStreamSong(ctx, query, directURL)
		if err != nil {
			slog.Error("stream song preparation failed", "chat", msg.Chat, "query", query, "error", err)
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't prepare that song for streaming: %v", err)})
		}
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
		track = streamTrackInfo{Title: parsed.Text, Artist: "Voice stream"}
	default:
		var err error
		wavPath, err = mediaToWAV(ctx, msg, reply)
		if err != nil {
			return err
		}
		track = quotedAudioTrack(ctx, msg, wavPath)
	}
	defer os.Remove(wavPath)

	if number != "" {
		if err := streaming.StreamNumber(ctx, number, wavPath, msg.Sender); err != nil {
			slog.Error("stream number failed", "chat", msg.Chat, "number", number, "error", err)
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't call %s: %v", number, err)})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Called %s and started streaming.", number)})
	}

	var targets []string
	if !hadActiveCall {
		info, err := msg.GroupService.GetInfo(ctx, msg.Chat)
		if err != nil {
			slog.Error("stream roster lookup failed", "chat", msg.Chat, "error", err)
			return reply(ctx, command.Reply{Text: "Couldn't read the group member list."})
		}
		targets = make([]string, 0, len(info.Participants))
		for _, p := range info.Participants {
			if p.JID == "" || p.JID == info.BotJID || p.JID == info.BotLID {
				continue
			}
			targets = append(targets, p.JID)
		}
		if len(targets) == 0 {
			return reply(ctx, command.Reply{Text: "No other members to call in this group."})
		}
	}

	var streamErr error
	if hadActiveCall {
		streamErr = streaming.StreamExistingCall(ctx, groupJID, wavPath, msg.Sender)
	} else {
		streamErr = streaming.Stream(ctx, groupJID, targets, wavPath, msg.Sender)
	}
	if streamErr != nil {
		slog.Error("stream start failed", "chat", msg.Chat, "error", streamErr)
		if strings.Contains(streamErr.Error(), "only the call controller can change the stream") {
			controller := streaming.Controller()
			return reply(ctx, command.Reply{Text: fmt.Sprintf("@%s is the controller. Only they can change the songs.", jidUser(controller)), Mentions: []string{controller}})
		}
		if strings.Contains(streamErr.Error(), "active call belongs to another group") || strings.Contains(streamErr.Error(), "another call is being started") {
			return reply(ctx, command.Reply{Text: streaming.BusyMessage()})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't start the group call: %v", streamErr)})
	}

	card, cardErr := renderStreamCard(ctx, track)
	if cardErr != nil {
		slog.Warn("render stream card failed", "chat", msg.Chat, "error", cardErr)
		if textMode {
			return reply(ctx, command.Reply{Text: "Started speaking in the group call."})
		}
		return reply(ctx, command.Reply{Text: "Started streaming into the group call."})
	}
	duration := formatDuration(track.Duration)
	if duration == "" {
		duration = "--:--"
	}
	caption := fmt.Sprintf("🔊 *%s*\n%s · %s", track.Title, track.Artist, duration)
	return reply(ctx, command.Reply{Image: &command.ImageReply{Data: card, MIMEType: "image/jpeg", Caption: caption}})
}

func isStreamSongRequest(args []string) bool {
	if len(args) == 1 && isYouTubeURL(args[0]) {
		return true
	}
	if len(args) == 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "play", "song", "music", "youtube", "yt":
		return true
	default:
		return false
	}
}

func parseStreamSongRequest(args []string) (query, directURL string) {
	if len(args) == 1 && isYouTubeURL(args[0]) {
		return strings.TrimSpace(args[0]), strings.TrimSpace(args[0])
	}
	if len(args) == 0 {
		return "", ""
	}
	return strings.TrimSpace(strings.Join(args[1:], " ")), ""
}

func prepareStreamSong(ctx context.Context, query, directURL string) (string, streamTrackInfo, error) {
	opt, _ := presetToOption("audio")
	if directURL != "" {
		safeURL, err := validateMediaURL(ctx, directURL)
		if err != nil {
			return "", streamTrackInfo{}, err
		}
		meta, err := probeMedia(ctx, safeURL)
		if err != nil {
			return "", streamTrackInfo{}, err
		}
		mf, err := downloadOption(ctx, safeURL, opt)
		if err != nil {
			return "", streamTrackInfo{}, err
		}
		defer mf.Close()
		wavPath, err := streaming.ConvertToWAV(ctx, mf.Data)
		if err != nil {
			return "", streamTrackInfo{}, err
		}
		return wavPath, streamTrackInfo{Title: meta.Title, Artist: firstNonEmpty(meta.Channel, meta.Uploader, "YouTube"), Duration: meta.Duration, ThumbnailURL: meta.Thumbnail}, nil
	}
	if query == "" {
		return "", streamTrackInfo{}, fmt.Errorf("provide a YouTube song name or URL")
	}
	results, err := searchYouTube(ctx, query, 3)
	if err != nil {
		return "", streamTrackInfo{}, err
	}
	var lastErr error
	for _, result := range results {
		safeURL, err := validateMediaURL(ctx, result.URL)
		if err != nil {
			lastErr = err
			continue
		}
		mf, err := downloadOption(ctx, safeURL, opt)
		if err != nil {
			lastErr = err
			continue
		}
		wavPath, err := streaming.ConvertToWAV(ctx, mf.Data)
		mf.Close()
		if err != nil {
			lastErr = err
			continue
		}
		thumb := strings.TrimSpace(result.Thumbnail)
		if thumb == "" && result.ID != "" {
			thumb = "https://i.ytimg.com/vi/" + result.ID + "/hqdefault.jpg"
		}
		return wavPath, streamTrackInfo{
			Title: result.Title, Artist: firstNonEmpty(result.Channel, "YouTube"),
			Duration: result.Duration, ThumbnailURL: thumb,
		}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no playable YouTube result was found")
	}
	return "", streamTrackInfo{}, lastErr
}

func quotedAudioTrack(ctx context.Context, msg command.Message, wavPath string) streamTrackInfo {
	track := streamTrackInfo{
		Title: strings.TrimSpace(msg.QuotedText), Artist: "Audio stream",
		Duration: wavDurationSeconds(wavPath),
	}
	if track.Title == "" {
		track.Title = "Audio stream"
		return track
	}
	track.Title = truncateRunes(strings.Join(strings.Fields(track.Title), " "), 100)
	if isYouTubeURL(track.Title) {
		return track
	}
	if results, err := searchYouTube(ctx, track.Title, 1); err == nil && len(results) > 0 {
		result := results[0]
		track.Artist = firstNonEmpty(result.Channel, "YouTube")
		track.ThumbnailURL = strings.TrimSpace(result.Thumbnail)
		if track.ThumbnailURL == "" && result.ID != "" {
			track.ThumbnailURL = "https://i.ytimg.com/vi/" + result.ID + "/hqdefault.jpg"
		}
	}
	return track
}

func wavDurationSeconds(path string) float64 {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 44 {
		return 0
	}
	return float64(info.Size()-44) / (16000 * 2)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

// mediaToWAV downloads the replied-to audio and converts it to WAV, replying with
// a user-facing error and returning a non-nil error on failure.
func mediaToWAV(ctx context.Context, msg command.Message, reply command.ReplyFunc) (string, error) {
	src := streamMediaSource(msg)
	if src == nil {
		return "", reply(ctx, command.Reply{Text: fmt.Sprintf("Reply to audio, or use %sstream play <song name or YouTube URL> to stream a song, %sstream <text> to speak, or %sstream <number> to call.", botPrefix(), botPrefix(), botPrefix())})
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
