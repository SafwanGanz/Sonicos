package shazam

import (
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func synthPCM16LESeconds(seconds int) []byte {
	n := seconds * SampleRate
	pcm := make([]byte, n*2)
	freqs := []float64{440.0, 880.0, 1760.0, 4000.0}
	for i := range n {
		t := float64(i) / float64(SampleRate)
		var v float64
		for _, f := range freqs {
			v += math.Sin(2.0 * math.Pi * f * t)
		}
		sample := int16((v / float64(len(freqs))) * 12000.0)
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(sample))
	}
	return pcm
}

func TestFingerprintSamplesHeaderAndCRC(t *testing.T) {
	pcm := synthPCM16LESeconds(4)
	sig, err := FingerprintPCM16LE(pcm)
	if err != nil {
		t.Fatalf("FingerprintPCM16LE failed: %v", err)
	}
	if sig.PeakCount == 0 {
		t.Fatal("expected non-zero PeakCount for multi-tone audio")
	}
	if sig.SampleMS != 4000 || sig.NumSamples != 4*SampleRate {
		t.Fatalf("unexpected sample metadata: %+v", sig)
	}
	const prefix = "data:audio/vnd.shazam.sig;base64,"
	if !strings.HasPrefix(sig.URI, prefix) {
		t.Fatalf("missing data URI prefix: %q", sig.URI[:min(40, len(sig.URI))])
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sig.URI, prefix))
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	if len(raw) <= 56 {
		t.Fatalf("signature too short: %d", len(raw))
	}
	if got := binary.LittleEndian.Uint32(raw[0:4]); got != 0xcafe2580 {
		t.Fatalf("magic1 = %#x, want 0xcafe2580", got)
	}
	if got := binary.LittleEndian.Uint32(raw[12:16]); got != 0x94119c00 {
		t.Fatalf("magic2 = %#x, want 0x94119c00", got)
	}
	if got := binary.LittleEndian.Uint32(raw[28:32]); got != uint32(3<<27) {
		t.Fatalf("shifted_sample_rate_id = %#x, want %#x", got, uint32(3<<27))
	}
	if got := binary.LittleEndian.Uint32(raw[44:48]); got != uint32((15<<19)+0x40000) {
		t.Fatalf("fixed_value = %#x, want %#x", got, uint32((15<<19)+0x40000))
	}
	if got := binary.LittleEndian.Uint32(raw[48:52]); got != 0x40000000 {
		t.Fatalf("chunk marker = %#x, want 0x40000000", got)
	}
	wantCRC := crc32.ChecksumIEEE(raw[8:])
	if gotCRC := binary.LittleEndian.Uint32(raw[4:8]); gotCRC != wantCRC {
		t.Fatalf("crc32 = %#x, want %#x", gotCRC, wantCRC)
	}
}

func TestRecognizeSignatureHTTPMock(t *testing.T) {
	var hitMatch atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if !strings.HasPrefix(r.URL.Path, "/discovery/v5/en-US/US/iphone/-/tag/") {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("X-Shazam-Platform") != "IPHONE" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("unexpected headers: %+v", r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"signature":{"uri":"data:audio/vnd.shazam.sig;base64,`) || !strings.Contains(string(body), `"timezone":"UTC"`) {
			t.Fatalf("unexpected body: %s", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		if hitMatch.Load() {
			_, _ = w.Write([]byte(`{"matches":[{"id":"1"}],"track":{"title":"Mock Song","subtitle":"Mock Artist","url":"https://www.shazam.com/track/1","share":{"href":"https://www.shazam.com/track/1/mock-song"}}}`))
		} else {
			_, _ = w.Write([]byte(`{"matches":[]}`))
		}
	}))
	defer srv.Close()

	orig := discoveryBaseURL
	discoveryBaseURL = srv.URL
	t.Cleanup(func() { discoveryBaseURL = orig })

	sig, err := FingerprintPCM16LE(synthPCM16LESeconds(3))
	if err != nil {
		t.Fatal(err)
	}

	// Empty matches -> nil match, nil error
	m, err := RecognizeSignature(t.Context(), srv.Client(), sig)
	if err != nil || m != nil {
		t.Fatalf("expected (nil, nil) on empty matches, got (%+v, %v)", m, err)
	}

	// Match populated -> parsed Match
	hitMatch.Store(true)
	m, err = RecognizeSignature(t.Context(), srv.Client(), sig)
	if err != nil || m == nil {
		t.Fatalf("expected match, got (%+v, %v)", m, err)
	}
	if m.Title != "Mock Song" || m.Artist != "Mock Artist" || m.SongLink != "https://www.shazam.com/track/1/mock-song" {
		t.Fatalf("unexpected parsed match: %+v", m)
	}
}

func TestRecognizePCM16LETriesMiddleThenStart(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"matches":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"matches":[{"id":"2"}],"track":{"title":"Opening Track","subtitle":"Opening Artist","url":"https://www.shazam.com/track/2"}}`))
	}))
	defer srv.Close()

	orig := discoveryBaseURL
	discoveryBaseURL = srv.URL
	t.Cleanup(func() { discoveryBaseURL = orig })

	// 20 seconds -> longer than 12s -> middle returns empty, fallback tries opening 12s.
	pcm := synthPCM16LESeconds(20)
	m, err := RecognizePCM16LE(t.Context(), srv.Client(), pcm)
	if err != nil || m == nil {
		t.Fatalf("expected fallback opening match, got (%+v, %v)", m, err)
	}
	if calls.Load() != 2 || m.Title != "Opening Track" {
		t.Fatalf("expected 2 requests and Opening Track, got calls=%d match=%+v", calls.Load(), m)
	}
}
