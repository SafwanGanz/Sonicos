package streaming

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"

	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/polymorfa/hypermeow/types"
	"github.com/purpshell/meowcaller"
)

// maxGroupCallTargets is meowcaller's (and WhatsApp's) per-offer participant cap.
const maxGroupCallTargets = 31

var (
	mu          sync.Mutex
	client      *meowcaller.Client
	callUnmuter func(context.Context, string, types.JID) error
	active      *meowcaller.Call
	activeGroup string
	player      *meowcaller.Player
)

// SetClient installs the meowcaller engine and registers the inbound-call handler
// so the bot auto-joins group voice chats it is rung into (muted). It must be
// called before the WhatsApp client connects so call event handlers are in place.
func SetClient(c *meowcaller.Client) {
	mu.Lock()
	client = c
	mu.Unlock()
	if c != nil {
		c.OnIncomingCall(handleIncoming)
	}
}

// SetCallUnmuter installs the WhatsApp signaling callback used to unmute an
// incoming group call before sending audio.
func SetCallUnmuter(unmuter func(context.Context, string, types.JID) error) {
	mu.Lock()
	callUnmuter = unmuter
	mu.Unlock()
}

// Client returns the configured engine, or nil if unset.
func Client() *meowcaller.Client {
	mu.Lock()
	defer mu.Unlock()
	return client
}

// Active reports whether the bot is currently in a call it can stream into.
func Active() bool {
	mu.Lock()
	defer mu.Unlock()
	return active != nil
}

// handleIncoming auto-answers a group voice call the bot is rung into and stays
// there muted (playing nothing) until a !stream command starts playback.
func handleIncoming(call *meowcaller.Call) {
	if _, isGroup := call.GroupState(); !isGroup {
		slog.Info("ignoring non-group incoming call", "call_id", call.ID())
		return
	}
	if err := call.Answer(); err != nil {
		slog.Error("answer group call failed", "call_id", call.ID(), "error", err)
		return
	}

	mu.Lock()
	prev := active
	active = call
	activeGroup = ""
	mu.Unlock()

	if prev != nil && prev != call {
		go func() {
			if err := prev.Hangup(); err != nil {
				slog.Warn("hangup previous call failed", "call_id", prev.ID(), "error", err)
			}
		}()
	}

	call.OnEnd(func(reason string) {
		slog.Info("joined group call ended", "call_id", call.ID(), "reason", reason)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			player = nil
		}
		mu.Unlock()
	})

	slog.Info("joined group voice call (muted)", "call_id", call.ID())
}

// ConvertToWAV converts arbitrary audio bytes into a 16 kHz mono signed-16-bit
// WAV file via ffmpeg and returns its path. The caller must remove the file.
func ConvertToWAV(ctx context.Context, data []byte) (string, error) {
	in, err := os.CreateTemp("", "sonicos-stream-in-*.bin")
	if err != nil {
		return "", err
	}
	inPath := in.Name()
	defer os.Remove(inPath)
	if _, err := in.Write(data); err != nil {
		in.Close()
		return "", err
	}
	in.Close()

	out, err := os.CreateTemp("", "sonicos-stream-out-*.wav")
	if err != nil {
		return "", err
	}
	outPath := out.Name()
	out.Close()

	bin := os.Getenv("FFMPEG_PATH")
	if bin == "" {
		bin = "ffmpeg"
	}
	cmd := exec.CommandContext(ctx, bin,
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", inPath,
		"-map", "0:a:0", "-vn",
		"-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", "-sample_fmt", "s16", "-f", "wav",
		outPath,
	)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		os.Remove(outPath)
		return "", fmt.Errorf("ffmpeg convert: %w: %s", err, string(outBytes))
	}
	info, err := os.Stat(outPath)
	if err != nil {
		os.Remove(outPath)
		return "", fmt.Errorf("stat converted wav: %w", err)
	}
	size := info.Size()
	slog.Info("converted audio to wav", "path", outPath, "bytes", size, "input_bytes", len(data))
	if size <= 0 {
		os.Remove(outPath)
		return "", fmt.Errorf("ffmpeg produced empty wav")
	}
	probe, err := meowcaller.WAVFile(outPath)
	if err != nil {
		os.Remove(outPath)
		return "", fmt.Errorf("ffmpeg produced invalid wav: %w", err)
	}
	_, err = probe.ReadFrame()
	closeErr := probe.Close()
	if err != nil {
		os.Remove(outPath)
		if err == io.EOF {
			return "", fmt.Errorf("ffmpeg produced wav without audio samples")
		}
		return "", fmt.Errorf("read converted wav: %w", err)
	}
	if closeErr != nil {
		os.Remove(outPath)
		return "", fmt.Errorf("close converted wav: %w", closeErr)
	}
	return outPath, nil
}

// Stream plays the given WAV file into the group's call, reusing the call the bot
// is already in (e.g. one it auto-joined when rung) and otherwise starting a group
// call bound to groupJID that rings the first maxGroupCallTargets members in targets.
func Stream(ctx context.Context, groupJID types.JID, targets []string, wavPath string) error {
	c := Client()
	if c == nil {
		return fmt.Errorf("call engine not ready")
	}

	src, err := meowcaller.WAVFile(wavPath)
	if err != nil {
		return fmt.Errorf("open audio: %w", err)
	}

	call, incoming, err := reuseOrPlace(ctx, c, groupJID, targets)
	if err != nil {
		return err
	}
	if call == nil {
		return fmt.Errorf("could not start the group call")
	}
	if incoming {
		mu.Lock()
		unmute := callUnmuter
		mu.Unlock()
		if unmute == nil {
			return fmt.Errorf("call unmute signaling is not configured")
		}
		if err := unmute(ctx, call.ID(), call.Peer()); err != nil {
			return fmt.Errorf("unmute incoming group call: %w", err)
		}
	}
	play(call, src)
	slog.Info("streaming audio into group call", "group", groupJID.String(), "call_id", call.ID(), "state", call.State())
	return nil
}

// TextToSpeech generates speech from text via the edge-tts CLI and returns the
// audio bytes (mp3). The voice defaults to a warm, youthful female voice and can
// be overridden with EDGE_TTS_VOICE; the binary with EDGE_TTS_PATH.
// TextToSpeech synthesizes speech for voice-call streaming using the shared AI/TTS router
// with edge-tts as local fallback.
func TextToSpeech(ctx context.Context, text string) ([]byte, error) {
	return TextToSpeechWithOptions(ctx, text, os.Getenv("EDGE_TTS_VOICE"), "", "")
}

// TextToSpeechWithOptions synthesizes speech with optional voice, emotional mood, and provider override.
func TextToSpeechWithOptions(ctx context.Context, text, voice, mood, provider string) ([]byte, error) {
	res, err := ai.Default().SynthesizeTTS(ctx, ai.TTSRequest{
		Text:     text,
		Voice:    voice,
		Mood:     mood,
		Provider: provider,
		EdgeFallback: func(fbCtx context.Context, fbText, fbVoice string) ([]byte, error) {
			return edgeTTS(fbCtx, fbText, fbVoice)
		},
	})
	if err != nil {
		return nil, err
	}
	slog.Info("generated speech", "provider", res.Provider, "voice", res.Voice, "bytes", len(res.Audio), "text_len", len(text))
	return res.Audio, nil
}

func edgeTTS(ctx context.Context, text, voice string) ([]byte, error) {
	bin := os.Getenv("EDGE_TTS_PATH")
	if bin == "" {
		bin = "edge-tts"
	}
	if voice == "" {
		voice = os.Getenv("EDGE_TTS_VOICE")
	}
	if voice == "" {
		voice = "en-US-EmmaNeural"
	}

	out, err := os.CreateTemp("", "sonicos-tts-*.mp3")
	if err != nil {
		return nil, err
	}
	outPath := out.Name()
	out.Close()
	defer os.Remove(outPath)

	cmd := exec.CommandContext(ctx, bin, "--voice", voice, "--text", text, "--write-media", outPath)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("edge-tts: %w: %s", err, string(outBytes))
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("edge-tts produced no audio")
	}
	return data, nil
}

// StreamNumber places a 1:1 call to the given phone number (e.g. "917306771605")
// and plays the WAV file into it.
func StreamNumber(ctx context.Context, number, wavPath string) error {
	c := Client()
	if c == nil {
		return fmt.Errorf("call engine not ready")
	}

	src, err := meowcaller.WAVFile(wavPath)
	if err != nil {
		return fmt.Errorf("open audio: %w", err)
	}

	slog.Info("placing direct call", "number", number)
	call, err := c.Call(ctx, number)
	if err != nil {
		slog.Error("place direct call failed", "number", number, "error", err)
		return fmt.Errorf("could not call %s: %w", number, err)
	}
	play(call, src)
	slog.Info("streaming audio into direct call", "number", number, "call_id", call.ID(), "state", call.State())
	return nil
}

// End hangs up the call the bot is currently in and leaves the voice chat.
func End(ctx context.Context) error {
	mu.Lock()
	call := active
	active = nil
	activeGroup = ""
	player = nil
	mu.Unlock()

	if call == nil {
		return fmt.Errorf("no active call")
	}
	if err := call.Hangup(); err != nil {
		return fmt.Errorf("hangup failed: %w", err)
	}
	slog.Info("ended active call", "call_id", call.ID())
	return nil
}

// play subscribes a fresh player to call, stopping any previous one first so only
// one source plays at a time (the bot is "muted" again once the source ends).
func play(call *meowcaller.Call, src meowcaller.AudioSource) {
	mu.Lock()
	old := player
	mu.Unlock()
	if old != nil {
		old.Stop()
	}
	p := call.Play(src)
	mu.Lock()
	player = p
	mu.Unlock()
}

func reuseOrPlace(ctx context.Context, c *meowcaller.Client, groupJID types.JID, targets []string) (*meowcaller.Call, bool, error) {
	key := groupJID.String()

	mu.Lock()
	if active != nil {
		if activeCallMatchesGroup(activeGroup, key) {
			call := active
			incoming := activeGroup == ""
			mu.Unlock()
			slog.Info("reusing active group call", "group", key, "call_id", call.ID())
			return call, incoming, nil
		}
		oldCall, oldPlayer, oldGroup := active, player, activeGroup
		active = nil
		activeGroup = ""
		player = nil
		mu.Unlock()

		if oldPlayer != nil {
			oldPlayer.Stop()
		}
		if err := oldCall.Hangup(); err != nil {
			mu.Lock()
			if active == nil {
				active, activeGroup = oldCall, oldGroup
			}
			mu.Unlock()
			return nil, false, fmt.Errorf("end call in another group: %w", err)
		}
		slog.Info("ended active call for another group", "group", oldGroup, "call_id", oldCall.ID())
	} else {
		mu.Unlock()
	}

	if len(targets) > maxGroupCallTargets {
		targets = targets[:maxGroupCallTargets]
	}
	slog.Info("placing group call", "group", key, "targets", len(targets))
	call, err := c.GroupCallWithOptions(ctx, targets, meowcaller.GroupCallOptions{GroupJID: key})
	if err != nil {
		slog.Error("place group call failed", "group", key, "error", err)
		return nil, false, err
	}

	call.OnEnd(func(reason string) {
		slog.Info("group call ended", "group", key, "call_id", call.ID(), "reason", reason)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			player = nil
		}
		mu.Unlock()
	})

	mu.Lock()
	active = call
	activeGroup = key
	mu.Unlock()
	slog.Info("group call placed", "group", key, "call_id", call.ID())
	return call, false, nil
}

func activeCallMatchesGroup(activeGroup, requestedGroup string) bool {
	return activeGroup == "" || activeGroup == requestedGroup
}
