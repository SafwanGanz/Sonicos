package streaming

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/purpshell/meowcaller"
)

func TestFloat32ToPCM16ClampsAndEncodes(t *testing.T) {
	got := float32ToPCM16([]float32{-2, -0.5, 0, 0.5, 2})
	want := []int16{-32767, -16383, 0, 16383, 32767}
	if len(got) != len(want)*2 {
		t.Fatalf("encoded bytes = %d, want %d", len(got), len(want)*2)
	}
	for i, value := range want {
		if sample := int16(binary.LittleEndian.Uint16(got[i*2:])); sample != value {
			t.Errorf("sample %d = %d, want %d", i, sample, value)
		}
	}
}

func TestLFM3TurnDetectorBuffersSpeechAndCommitsAfterPause(t *testing.T) {
	call := &lfm3AICall{input: make(chan lfm3InputEvent, 64), output: newLFM3PCMSource(24000)}
	silence := make([]float32, meowcaller.FrameSamples)
	speech := make([]float32, meowcaller.FrameSamples)
	for i := range speech {
		speech[i] = 0.1 * float32(math.Sin(float64(i)*0.08))
	}
	call.PushInput(silence)
	call.PushInput(speech)
	call.PushInput(speech)
	if len(call.input) != 3 {
		t.Fatalf("buffered pre-roll and speech events = %d, want 3", len(call.input))
	}
	for i := 0; i < lfm3SpeechEndSilence; i++ {
		call.PushInput(silence)
	}
	if call.speaking {
		t.Fatal("turn stayed open after configured silence")
	}
	if !call.responseLive.Load() {
		t.Fatal("response was not marked pending after turn completion")
	}
	var last lfm3InputEvent
	for len(call.input) > 0 {
		last = <-call.input
	}
	if last.kind != lfm3CompleteTurn {
		t.Fatalf("last input event kind = %d, want complete turn", last.kind)
	}
}

func TestLFM3PCMSourceResamplesAndFrames(t *testing.T) {
	source := newLFM3PCMSource(24000)
	pcm := make([]byte, 1440*2) // 60 ms at 24 kHz -> 960 call samples at 16 kHz.
	for i := 0; i < 1440; i++ {
		value := int16(10000 * math.Sin(float64(i)*0.03))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(value))
	}
	source.Push(pcm)
	frame, err := source.ReadFrame()
	if err != nil || len(frame) != meowcaller.FrameSamples {
		t.Fatalf("frame len=%d err=%v, want %d samples", len(frame), err, meowcaller.FrameSamples)
	}
	if frameRMS(frame) < 0.1 {
		t.Fatalf("resampled frame is unexpectedly quiet: RMS %.3f", frameRMS(frame))
	}
}

func TestLFM3PCMSourceClearDropsQueuedAudio(t *testing.T) {
	source := newLFM3PCMSource(24000)
	source.Push(make([]byte, 1440*2))
	source.Clear()
	frame, err := source.ReadFrame()
	if err != nil || len(frame) != meowcaller.FrameSamples || frameRMS(frame) != 0 {
		t.Fatalf("cleared source returned non-silence or bad frame: len=%d rms=%f err=%v", len(frame), frameRMS(frame), err)
	}
}

func TestLFM3ResponseAudioBufferAssemblesDeltasUntilComplete(t *testing.T) {
	buffer := &lfm3ResponseAudioBuffer{}
	buffer.Begin()
	buffer.Append([]byte{1, 2})
	buffer.Append([]byte{3, 4})
	if got := len(buffer.Take()); got != 4 {
		t.Fatalf("assembled PCM bytes = %d, want 4", got)
	}
}

func TestLFM3ResponseAudioBufferDropsCancelledResponse(t *testing.T) {
	buffer := &lfm3ResponseAudioBuffer{}
	buffer.Begin()
	buffer.Append([]byte{1, 2})
	buffer.Cancel()
	buffer.Append([]byte{3, 4})
	if got := buffer.Take(); len(got) != 0 {
		t.Fatalf("cancelled response retained %d PCM bytes", len(got))
	}
	buffer.Begin()
	buffer.Append([]byte{5, 6})
	if got := buffer.Take(); len(got) != 2 || got[0] != 5 {
		t.Fatalf("new response after cancel = %v", got)
	}
}
