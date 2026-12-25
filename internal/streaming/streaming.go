package streaming

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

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
	controller  string
	starting    bool
	player      *meowcaller.Player
	aiCall      *liveAICall
)

const busyMessage = "Sonicos is busy right now. Try again later when the bot is free."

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
	return active != nil && active.State() != meowcaller.CallPhaseEnded
}

// ActiveForGroup reports whether a live call can be reused for this group.
func ActiveForGroup(groupJID types.JID) bool {
	mu.Lock()
	defer mu.Unlock()
	return active != nil && active.State() != meowcaller.CallPhaseEnded &&
		activeCallMatchesGroup(activeGroup, groupJID.String())
}

// BusyMessage is the user-facing response when another call is already active.
func BusyMessage() string { return busyMessage }

// BusyForCall reports whether callID is competing with a different active call.
func BusyForCall(callID string) bool {
	mu.Lock()
	defer mu.Unlock()
	return starting || (active != nil && active.State() != meowcaller.CallPhaseEnded && active.ID() != callID)
}

// Controller returns the current call's stream controller, if one is known.
func Controller() string {
	mu.Lock()
	defer mu.Unlock()
	return controller
}

// TakeControl assigns the active call's stream controller after the caller has
// verified an appropriate group-level permission.
func TakeControl(sender string) bool {
	mu.Lock()
	defer mu.Unlock()
	if active == nil || active.State() == meowcaller.CallPhaseEnded || sender == "" {
		return false
	}
	controller = sender
	return true
}

// StartAICall attaches Sonicos Voice to the already active group call.
func StartAICall(ctx context.Context, groupJID types.JID) error {
	mu.Lock()
	call := active
	unmute := callUnmuter
	if call == nil || call.State() == meowcaller.CallPhaseEnded || !activeCallMatchesGroup(activeGroup, groupJID.String()) {
		mu.Unlock()
		return fmt.Errorf("the bot must already be in an active call for this group")
	}
	if aiCall != nil {
		mu.Unlock()
		return fmt.Errorf("AI voice mode is already active")
	}
	mu.Unlock()

	session, err := connectVoiceSession(ctx, groupJID.String(), preferredVoice(groupJID.String()))
	if err != nil {
		return err
	}
	if unmute == nil {
		session.Close()
		return fmt.Errorf("call unmute signaling is not configured")
	}
	if err := unmute(ctx, call.ID(), call.Peer()); err != nil {
		session.Close()
		return fmt.Errorf("unmute group call for Sonicos Voice: %w", err)
	}
	mu.Lock()
	if active != call || aiCall != nil {
		mu.Unlock()
		session.Close()
		return fmt.Errorf("call changed while starting AI voice mode")
	}
	oldPlayer := player
	aiCall = session
	player = session.player
	mu.Unlock()
	if oldPlayer != nil {
		oldPlayer.Stop()
	}

	call.Receive(meowcaller.SinkFunc(func(frame []float32) {
		session.PushInput(frame)
	}))
	call.Subscribe(session.player)
	slog.Info("Sonicos Voice attached to group call", "call_id", call.ID())
	call.OnEnd(func(reason string) {
		StopAICall()
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			controller = ""
			player = nil
		}
		mu.Unlock()
		slog.Info("AI voice call ended", "reason", reason)
	})
	return nil
}

// StopAICall stops the AI audio bridge while leaving the group call active.
func StopAICall() {
	mu.Lock()
	session := aiCall
	aiCall = nil
	call := active
	if session != nil && player == session.player {
		player = nil
	}
	mu.Unlock()
	if call != nil {
		call.Receive(nil)
	}
	if session != nil {
		session.Close()
	}
}

// AICallActive reports whether Sonicos Voice is attached to the active call.
func AICallActive() bool {
	mu.Lock()
	defer mu.Unlock()
	return aiCall != nil
}

// CanControl reports whether sender matches the person who invited or started
// the current call. With no active call, a new caller may become controller.
func CanControl(sender string) bool {
	mu.Lock()
	defer mu.Unlock()
	if active == nil || active.State() == meowcaller.CallPhaseEnded {
		return true
	}
	return sameJID(sender, controller)
}

func sameJID(a, b string) bool {
	aJID, aErr := types.ParseJID(a)
	bJID, bErr := types.ParseJID(b)
	if aErr != nil || bErr != nil || aJID.IsEmpty() || bJID.IsEmpty() {
		return a == b && a != ""
	}
	aJID, bJID = aJID.ToNonAD(), bJID.ToNonAD()
	return aJID == bJID || aJID.User == bJID.User
}

// handleIncoming auto-answers a group voice call the bot is rung into and stays
// there muted (playing nothing) until a !stream command starts playback.
func handleIncoming(call *meowcaller.Call) {
	groupState, isGroup := call.GroupState()
	if !isGroup {
		slog.Info("ignoring non-group incoming call", "call_id", call.ID())
		return
	}
	slog.Info("incoming group call offer received", "call_id", call.ID(),
		"transaction", groupState.TransactionID, "participants", len(groupState.Participants))
	call.OnStateChange(func(state meowcaller.CallPhase) {
		slog.Info("group call state changed", "call_id", call.ID(), "state", state)
	})
	call.OnGroupState(func(state meowcaller.GroupCallState) {
		if state.TransactionID == 0 || call.State() != meowcaller.CallPhaseActive || hasOtherConnectedParticipants(call, state) {
			return
		}
		go leaveWhenCallRemainsEmpty(call, state.TransactionID)
	})
	call.OnEnd(func(reason string) {
		slog.Warn("incoming group call ended", "call_id", call.ID(), "reason", reason)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			controller = ""
			player = nil
		}
		mu.Unlock()
	})

	mu.Lock()
	if starting || (active != nil && active.State() != meowcaller.CallPhaseEnded && active != call) {
		mu.Unlock()
		slog.Info("rejecting incoming group call while busy", "call_id", call.ID())
		if err := call.Reject(); err != nil {
			slog.Warn("reject busy incoming call failed", "call_id", call.ID(), "error", err)
		}
		return
	}
	active = call
	activeGroup = groupState.GroupJID.ToNonAD().String()
	controller = call.Peer().String()
	mu.Unlock()

	slog.Info("sending group call accept", "call_id", call.ID(), "state", call.State())
	if err := call.Answer(); err != nil {
		slog.Error("answer group call failed", "call_id", call.ID(), "state", call.State(), "error", err)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			controller = ""
			player = nil
		}
		mu.Unlock()
		return
	}
	slog.Info("group call accept sent", "call_id", call.ID(), "state", call.State())

	slog.Info("group call accepted; waiting for media connection", "call_id", call.ID(), "state", call.State())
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
		"-af", "aresample=resampler=swr:filter_size=64:phase_shift=10:dither_method=triangular",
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
func Stream(ctx context.Context, groupJID types.JID, targets []string, wavPath, controllerJID string) error {
	return stream(ctx, groupJID, targets, wavPath, true, controllerJID)
}

// StreamExistingCall plays into a live call already associated with the group.
// It avoids unexpectedly starting a new call if media preparation outlasts it.
func StreamExistingCall(ctx context.Context, groupJID types.JID, wavPath, controllerJID string) error {
	return stream(ctx, groupJID, nil, wavPath, false, controllerJID)
}

// StreamExistingCallAsOwner lets the owner take control of an already active
// group call before replacing its audio. The caller must enforce owner access.
func StreamExistingCallAsOwner(ctx context.Context, groupJID types.JID, wavPath, ownerJID string) error {
	mu.Lock()
	if active == nil || active.State() == meowcaller.CallPhaseEnded || !activeCallMatchesGroup(activeGroup, groupJID.String()) {
		mu.Unlock()
		return fmt.Errorf("no active call for that group")
	}
	controller = ownerJID
	mu.Unlock()
	return stream(ctx, groupJID, nil, wavPath, false, ownerJID)
}

func stream(ctx context.Context, groupJID types.JID, targets []string, wavPath string, allowCreate bool, controllerJID string) error {
	c := Client()
	if c == nil {
		return fmt.Errorf("call engine not ready")
	}

	src, err := meowcaller.WAVFile(wavPath)
	if err != nil {
		return fmt.Errorf("open audio: %w", err)
	}

	call, _, err := reuseOrPlace(ctx, c, groupJID, targets, allowCreate, controllerJID)
	if err != nil {
		_ = src.Close()
		return err
	}
	if call == nil {
		_ = src.Close()
		return fmt.Errorf("could not start the group call")
	}
	mu.Lock()
	isController := active == call && sameJID(controllerJID, controller)
	mu.Unlock()
	if !isController {
		_ = src.Close()
		return fmt.Errorf("only the call controller can change the stream")
	}
	mu.Lock()
	unmute := callUnmuter
	mu.Unlock()
	if unmute == nil {
		_ = src.Close()
		return fmt.Errorf("call unmute signaling is not configured")
	}
	if err := unmute(ctx, call.ID(), call.Peer()); err != nil {
		_ = src.Close()
		return fmt.Errorf("unmute group call: %w", err)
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
func StreamNumber(ctx context.Context, number, wavPath, controllerJID string) error {
	c := Client()
	if c == nil {
		return fmt.Errorf("call engine not ready")
	}

	src, err := meowcaller.WAVFile(wavPath)
	if err != nil {
		return fmt.Errorf("open audio: %w", err)
	}
	mu.Lock()
	if starting || (active != nil && active.State() != meowcaller.CallPhaseEnded) {
		mu.Unlock()
		_ = src.Close()
		return fmt.Errorf("another call is already active")
	}
	starting = true
	mu.Unlock()

	slog.Info("placing direct call", "number", number)
	call, err := c.Call(ctx, number)
	if err != nil {
		mu.Lock()
		starting = false
		mu.Unlock()
		slog.Error("place direct call failed", "number", number, "error", err)
		return fmt.Errorf("could not call %s: %w", number, err)
	}
	call.OnEnd(func(reason string) {
		slog.Info("direct call ended", "number", number, "call_id", call.ID(), "reason", reason)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			controller = ""
			player = nil
		}
		mu.Unlock()
	})
	mu.Lock()
	active = call
	activeGroup = "direct:" + number
	controller = controllerJID
	starting = false
	mu.Unlock()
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
	controller = ""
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
// one source plays at a time. The call remains open after playback ends.
func play(call *meowcaller.Call, src meowcaller.AudioSource) {
	mu.Lock()
	old := player
	mu.Unlock()
	if old != nil {
		old.Stop()
	}
	p := meowcaller.NewPlayer()
	p.OnFinish(func() {
		mu.Lock()
		if active == call && player == p {
			player = nil
		}
		mu.Unlock()
		slog.Info("stream playback ended; keeping call open", "call_id", call.ID())
	})
	call.Subscribe(p)
	mu.Lock()
	player = p
	mu.Unlock()
	p.Play(src)
}

func hasOtherConnectedParticipants(call *meowcaller.Call, state meowcaller.GroupCallState) bool {
	self := make(map[string]struct{})
	for _, jid := range call.SelfJIDs() {
		jid = jid.ToNonAD()
		if !jid.IsEmpty() {
			self[jid.String()] = struct{}{}
			self[jid.User] = struct{}{}
		}
	}
	for _, participant := range state.Participants {
		jid := participant.JID.ToNonAD()
		if jid.IsEmpty() || participant.State != "connected" {
			continue
		}
		identities := []types.JID{jid, participant.PN.ToNonAD()}
		isSelf := false
		for _, identity := range identities {
			if identity.IsEmpty() {
				continue
			}
			if _, ok := self[identity.String()]; ok {
				isSelf = true
				break
			}
			if _, ok := self[identity.User]; ok {
				isSelf = true
				break
			}
		}
		if isSelf {
			continue
		}
		return true
	}
	return false
}

func leaveWhenCallRemainsEmpty(call *meowcaller.Call, observedTransaction uint32) {
	time.Sleep(5 * time.Second)
	mu.Lock()
	stillActive := active == call
	mu.Unlock()
	if !stillActive || call.State() != meowcaller.CallPhaseActive {
		return
	}
	state, ok := call.GroupState()
	if !ok || state.TransactionID < observedTransaction || hasOtherConnectedParticipants(call, state) {
		return
	}
	mu.Lock()
	if active != call {
		mu.Unlock()
		return
	}
	active = nil
	activeGroup = ""
	controller = ""
	player = nil
	mu.Unlock()
	if err := call.Hangup(); err != nil {
		slog.Warn("hangup empty group call failed", "call_id", call.ID(), "error", err)
		return
	}
	slog.Info("left group call after all other participants left", "call_id", call.ID())
}

func reuseOrPlace(ctx context.Context, c *meowcaller.Client, groupJID types.JID, targets []string, allowCreate bool, controllerJID string) (*meowcaller.Call, bool, error) {
	key := groupJID.String()

	mu.Lock()
	if active != nil && active.State() == meowcaller.CallPhaseEnded {
		active = nil
		activeGroup = ""
		controller = ""
		player = nil
	}
	if active != nil {
		if activeCallMatchesGroup(activeGroup, key) {
			call := active
			incoming := activeGroup == ""
			if incoming {
				activeGroup = key
			}
			mu.Unlock()
			slog.Info("reusing active group call", "group", key, "call_id", call.ID())
			return call, incoming, nil
		}
		mu.Unlock()
		return nil, false, fmt.Errorf("active call belongs to another group")
	}
	if starting {
		mu.Unlock()
		return nil, false, fmt.Errorf("another call is being started")
	}
	if !allowCreate {
		mu.Unlock()
		return nil, false, fmt.Errorf("the invited group call ended before the audio was ready")
	}
	starting = true
	mu.Unlock()

	if len(targets) > maxGroupCallTargets {
		targets = targets[:maxGroupCallTargets]
	}
	slog.Info("placing group call", "group", key, "targets", len(targets))
	call, err := c.GroupCallWithOptions(ctx, targets, meowcaller.GroupCallOptions{GroupJID: key})
	if err != nil {
		mu.Lock()
		starting = false
		mu.Unlock()
		slog.Error("place group call failed", "group", key, "error", err)
		return nil, false, err
	}

	call.OnEnd(func(reason string) {
		slog.Info("group call ended", "group", key, "call_id", call.ID(), "reason", reason)
		mu.Lock()
		if active == call {
			active = nil
			activeGroup = ""
			controller = ""
			player = nil
		}
		mu.Unlock()
	})
	call.OnGroupState(func(state meowcaller.GroupCallState) {
		if state.TransactionID == 0 || call.State() != meowcaller.CallPhaseActive || hasOtherConnectedParticipants(call, state) {
			return
		}
		go leaveWhenCallRemainsEmpty(call, state.TransactionID)
	})

	mu.Lock()
	active = call
	activeGroup = key
	controller = controllerJID
	starting = false
	mu.Unlock()
	slog.Info("group call placed", "group", key, "call_id", call.ID())
	return call, false, nil
}

func activeCallMatchesGroup(activeGroup, requestedGroup string) bool {
	return activeGroup == "" || activeGroup == requestedGroup
}
