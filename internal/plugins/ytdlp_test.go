package plugins

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/media"
)

func withMockLookup(t *testing.T, fn func(context.Context, string) ([]netip.Addr, error)) {
	t.Helper()
	orig := lookupIPAddrs
	lookupIPAddrs = fn
	t.Cleanup(func() { lookupIPAddrs = orig })
}

func TestValidateMediaURL(t *testing.T) {
	withMockLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "rebind.example.com" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})

	ctx := context.Background()
	valid := []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://soundcloud.com/artist/track",
		"http://example.com/video.mp4",
	}
	for _, u := range valid {
		got, err := validateMediaURL(ctx, u)
		if err != nil {
			t.Fatalf("expected valid URL %q, got error: %v", u, err)
		}
		if got == "" {
			t.Fatalf("expected non-empty normalized URL for %q", u)
		}
	}

	invalid := []string{
		"",
		"--exec=whoami",
		"-o/tmp/x",
		"file:///etc/passwd",
		"ftp://example.com/a.mp4",
		"http://localhost/test",
		"http://127.0.0.1/test",
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.1/internal",
		"http://192.168.1.50/nas",
		"http://[::1]/local",
		"https://rebind.example.com/video",
		"https://mybox.internal/video",
	}
	for _, u := range invalid {
		if got, err := validateMediaURL(ctx, u); err == nil {
			t.Fatalf("expected invalid URL %q to fail, got %q", u, got)
		}
	}
}

func TestValidateMediaURLWithProxySkipsLocalDNSButBlocksLocalTargets(t *testing.T) {
	withMockLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
		return nil, context.DeadlineExceeded
	})
	t.Setenv("TIKTOK_PROXY", "socks5://127.0.0.1:1080")
	t.Setenv("MEDIA_PROXY", "")

	ctx := context.Background()
	got, err := validateMediaURL(ctx, "https://www.tiktok.com/@user/video/123")
	if err != nil {
		t.Fatalf("expected proxied TikTok URL to skip failing local DNS, got %v", err)
	}
	if got == "" {
		t.Fatal("expected normalized URL")
	}

	for _, blocked := range []string{"http://localhost/video", "http://127.0.0.1/video"} {
		if _, err := validateMediaURL(ctx, blocked); err == nil {
			t.Fatalf("expected %q to still be blocked even with proxy set", blocked)
		}
	}
}

func TestParseDownloadArgs(t *testing.T) {
	cases := []struct {
		args       []string
		wantURL    string
		wantPreset string
	}{
		{[]string{"https://youtu.be/abc"}, "https://youtu.be/abc", ""},
		{[]string{"audio", "https://youtu.be/abc"}, "https://youtu.be/abc", "audio"},
		{[]string{"https://youtu.be/abc", "720p"}, "https://youtu.be/abc", "720p"},
		{[]string{"480p", "https://vimeo.com/123"}, "https://vimeo.com/123", "480p"},
	}

	for _, tc := range cases {
		gotURL, gotPreset := parseDownloadArgs(tc.args)
		if gotURL != tc.wantURL || gotPreset != tc.wantPreset {
			t.Fatalf("parseDownloadArgs(%v) = (%q, %q), want (%q, %q)", tc.args, gotURL, gotPreset, tc.wantURL, tc.wantPreset)
		}
	}
}

func TestBuildQualityOptionsMultiResolution(t *testing.T) {
	meta := &ytdlpMeta{
		Title:    "Sample Video",
		Duration: 120,
		Formats: []ytdlpFormat{
			{FormatID: "140", Ext: "m4a", VCodec: "none", ACodec: "mp4a.40.2", Filesize: 2 << 20},
			{FormatID: "134", Ext: "mp4", VCodec: "avc1", ACodec: "none", Height: 360, Filesize: 4 << 20},
			{FormatID: "135", Ext: "mp4", VCodec: "avc1", ACodec: "none", Height: 480, Filesize: 8 << 20},
			{FormatID: "136", Ext: "mp4", VCodec: "avc1", ACodec: "none", Height: 720, Filesize: 14 << 20},
			{FormatID: "137", Ext: "mp4", VCodec: "avc1", ACodec: "none", Height: 1080, Filesize: 35 << 20},
		},
	}

	opts := buildQualityOptions(meta, maxFileSize)
	if len(opts) != 6 {
		t.Fatalf("expected 6 options (1080p, 720p, 480p, 360p + 2 audio) under 2GB limit, got %d: %+v", len(opts), opts)
	}
	for _, opt := range opts {
		if opt.Kind == "video" && opt.EstBytes > maxFileSize {
			t.Fatalf("did not expect oversized video tier %+v", opt)
		}
		if opt.Label == "" || opt.LabelHash == ([32]byte{}) {
			t.Fatalf("expected non-empty label and hash: %+v", opt)
		}
	}

	filtered := buildQualityOptions(meta, 25<<20)
	if len(filtered) != 5 {
		t.Fatalf("expected 5 options (720p, 480p, 360p + 2 audio) under custom 25MB limit, got %d: %+v", len(filtered), filtered)
	}
}

func TestBuildQualityOptionsAudioOnlyAndMissingHeight(t *testing.T) {
	audioMeta := &ytdlpMeta{
		Title:    "SoundCloud Track",
		Duration: 180,
		Formats: []ytdlpFormat{
			{FormatID: "http_mp3_128", Ext: "mp3", VCodec: "none", ACodec: "mp3", ABR: 128},
		},
	}
	audioOpts := buildQualityOptions(audioMeta, maxFileSize)
	if len(audioOpts) != 2 {
		t.Fatalf("expected 2 audio options for audio-only track, got %d", len(audioOpts))
	}
	for _, opt := range audioOpts {
		if opt.Kind != "audio" {
			t.Fatalf("expected only audio options, got %+v", opt)
		}
	}

	noHeightMeta := &ytdlpMeta{
		Title:    "Generic Video",
		Duration: 30,
		Formats: []ytdlpFormat{
			{FormatID: "0", Ext: "mp4", VCodec: "h264", ACodec: "aac", Filesize: 3 << 20},
		},
	}
	noHeightOpts := buildQualityOptions(noHeightMeta, maxFileSize)
	if len(noHeightOpts) != 3 {
		t.Fatalf("expected 3 options (Video Best + 2 audio), got %d", len(noHeightOpts))
	}
	if noHeightOpts[0].Kind != "video" {
		t.Fatalf("expected first option to be video, got %+v", noHeightOpts[0])
	}

	// Portrait Instagram Reels (9:16 -> 720x1280, 1080x1920) and tall/high-res videos
	// with Height > 1080 must still expose video download choices instead of audio-only.
	portraitReelMeta := &ytdlpMeta{
		Title: "Video by tlouphotographer",
		Formats: []ytdlpFormat{
			{FormatID: "dash-a", Ext: "m4a", VCodec: "none", ACodec: "mp4a.40.2"},
			{FormatID: "dash-720", Ext: "mp4", VCodec: "avc1", ACodec: "none", Width: 720, Height: 1280},
			{FormatID: "dash-1080", Ext: "mp4", VCodec: "avc1", ACodec: "none", Width: 1080, Height: 1920},
		},
	}
	reelOpts := buildQualityOptions(portraitReelMeta, maxFileSize)
	if len(reelOpts) != 4 {
		t.Fatalf("expected 4 options (1080p, 720p + 2 audio) for vertical IG reel, got %d: %+v", len(reelOpts), reelOpts)
	}
	if !strings.Contains(reelOpts[0].Label, "1080p") || !strings.Contains(reelOpts[1].Label, "720p") {
		t.Fatalf("expected 1080p and 720p options for vertical IG reel, got %+v", reelOpts)
	}

	// Tall / 4K video where Width is omitted and Height > 1080 must hit Best (HD+).
	tallOnlyMeta := &ytdlpMeta{
		Title: "Tall Reel Without Width",
		Formats: []ytdlpFormat{
			{FormatID: "0", Ext: "mp4", VCodec: "avc1", ACodec: "mp4a", Height: 1920},
		},
	}
	tallOpts := buildQualityOptions(tallOnlyMeta, maxFileSize)
	if len(tallOpts) != 3 || tallOpts[0].Kind != "video" || !strings.Contains(tallOpts[0].Label, "HD+") {
		t.Fatalf("expected Best (HD+) video + 2 audio options when Height=1920, got %+v", tallOpts)
	}

	// Single-stream extractor metadata with Formats omitted must still include video option.
	topLevelMeta := &ytdlpMeta{
		Title:  "Direct Clip",
		Ext:    "mp4",
		Width:  1080,
		Height: 1350,
	}
	topOpts := buildQualityOptions(topLevelMeta, maxFileSize)
	if len(topOpts) != 3 || topOpts[0].Kind != "video" || !strings.Contains(topOpts[0].Label, "1080p") {
		t.Fatalf("expected 1080p video + 2 audio options for top-level metadata, got %+v", topOpts)
	}
}

func TestPollSessionStoreMatchingPermissionsAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	store := &pollSessionStore{
		sessions: make(map[string]*dlPollSession),
		now:      func() time.Time { return now },
	}

	opts := buildQualityOptions(&ytdlpMeta{
		Title:    "Clip",
		Duration: 10,
		Formats: []ytdlpFormat{
			{FormatID: "mp4", VCodec: "h264", ACodec: "aac", Height: 720, Filesize: 2 << 20},
		},
	}, maxFileSize)

	store.Put("poll-1", &dlPollSession{
		Chat:      "group@g.us",
		Requester: "11111@s.whatsapp.net",
		URL:       "https://example.com/v",
		Title:     "Clip",
		Options:   opts,
	})

	// Non-requester in a group is denied.
	if _, _, ok := store.TryClaim("poll-1", command.Message{
		Chat:   "group@g.us",
		Sender: "22222@s.whatsapp.net",
		Group:  true,
		PollVote: &command.PollVote{
			PollMessageID:  "poll-1",
			SelectedHashes: [][]byte{opts[0].LabelHash[:]},
		},
	}); ok {
		t.Fatal("expected non-requester in group to be denied")
	}

	// Unknown poll ID is ignored.
	if _, _, ok := store.TryClaim("poll-unknown", command.Message{
		Chat:   "group@g.us",
		Sender: "11111@s.whatsapp.net",
		Group:  true,
		PollVote: &command.PollVote{
			PollMessageID:  "poll-unknown",
			SelectedHashes: [][]byte{opts[0].LabelHash[:]},
		},
	}); ok {
		t.Fatal("expected unknown poll ID to be ignored")
	}

	// Original requester claims option successfully (one-shot consumes session).
	voteMsg := command.Message{
		Chat:   "group@g.us",
		Sender: "11111:3@s.whatsapp.net",
		Group:  true,
		PollVote: &command.PollVote{
			PollMessageID:  "poll-1",
			SelectedHashes: [][]byte{opts[0].LabelHash[:]},
		},
	}
	_, claimedOpt, ok := store.TryClaim("poll-1", voteMsg)
	if !ok || claimedOpt.Label != opts[0].Label {
		t.Fatalf("expected requester claim to succeed, got ok=%v opt=%+v", ok, claimedOpt)
	}

	// Second vote on the same option OR another option on the same poll is rejected.
	if _, _, ok := store.TryClaim("poll-1", voteMsg); ok {
		t.Fatal("expected duplicate claim on consumed poll to be rejected")
	}
	if _, _, ok := store.TryClaim("poll-1", command.Message{
		Chat:   "group@g.us",
		Sender: "11111:3@s.whatsapp.net",
		Group:  true,
		PollVote: &command.PollVote{
			PollMessageID:  "poll-1",
			SelectedHashes: [][]byte{opts[1].LabelHash[:]},
		},
	}); ok {
		t.Fatal("expected second vote on another option of consumed poll to be rejected")
	}

	// Expiry removes old sessions.
	store.Put("poll-2", &dlPollSession{
		Chat:      "group@g.us",
		Requester: "11111@s.whatsapp.net",
		URL:       "https://example.com/v",
		Title:     "Clip",
		Options:   opts,
	})
	now = now.Add(dlPollSessionTTL + time.Second)
	if _, ok := store.Get("poll-2"); ok {
		t.Fatal("expected expired session to be pruned")
	}
}

func TestHandleDownloadPollVoteIgnoresUnknownPoll(t *testing.T) {
	replied := false
	err := handleDownloadPollVote(context.Background(), command.Message{
		Chat:   "123@s.whatsapp.net",
		Sender: "123@s.whatsapp.net",
		PollVote: &command.PollVote{
			PollMessageID:  "non-existent-poll",
			SelectedHashes: [][]byte{make([]byte, 32)},
		},
	}, func(context.Context, command.Reply) error {
		replied = true
		return nil
	})
	if err != nil {
		t.Fatalf("expected nil error on unknown poll vote, got %v", err)
	}
	if replied {
		t.Fatal("did not expect any reply for unknown poll vote")
	}
}

func TestLocalYTDLPProbeAndDownloadVideoAndAudio(t *testing.T) {
	if _, err := exec.LookPath(ytdlpBin); err != nil {
		t.Skip("yt-dlp not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	tmpDir := t.TempDir()
	sampleMP4 := filepath.Join(tmpDir, "sample.mp4")
	genCmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=15:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		sampleMP4,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate sample failed: %v\n%s", err, string(out))
	}
	mp4Bytes, err := os.ReadFile(sampleMP4)
	if err != nil {
		t.Fatalf("read sample mp4: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/clip.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4Bytes)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Local Smoke Test</title></head><body><video src="/clip.mp4"></video></body></html>`))
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	pageURL := srv.URL + "/watch"
	meta, err := probeMedia(ctx, pageURL)
	if err != nil {
		t.Fatalf("probeMedia failed: %v", err)
	}
	if !strings.Contains(meta.Title, "Local Smoke Test") {
		t.Fatalf("expected title containing 'Local Smoke Test', got %q", meta.Title)
	}

	opts := buildQualityOptions(meta, maxFileSize)
	if len(opts) < 2 {
		t.Fatalf("expected at least video + audio options, got %+v", opts)
	}

	var videoOpt, audioOpt *dlOption
	for i := range opts {
		if opts[i].Kind == "video" && videoOpt == nil {
			videoOpt = &opts[i]
		}
		if opts[i].Kind == "audio" && audioOpt == nil {
			audioOpt = &opts[i]
		}
	}
	if videoOpt == nil || audioOpt == nil {
		t.Fatalf("expected both video and audio options, got %+v", opts)
	}

	videoFile, err := downloadOption(ctx, pageURL, *videoOpt)
	if err != nil {
		t.Fatalf("downloadOption video failed: %v", err)
	}
	defer videoFile.Close()
	if !videoFile.Info.HasVideo || videoFile.MimeType != "video/mp4" || videoFile.Path == "" || videoFile.Size <= 0 || len(videoFile.Data) == 0 {
		t.Fatalf("unexpected video output: mime=%q hasVideo=%v path=%q size=%d len=%d", videoFile.MimeType, videoFile.Info.HasVideo, videoFile.Path, videoFile.Size, len(videoFile.Data))
	}

	audioFile, err := downloadOption(ctx, pageURL, *audioOpt)
	if err != nil {
		t.Fatalf("downloadOption audio failed: %v", err)
	}
	defer audioFile.Close()
	if audioFile.Info.HasVideo || !audioFile.Info.HasAudio || audioFile.MimeType != "audio/mpeg" || audioFile.Path == "" || audioFile.Size <= 0 || len(audioFile.Data) == 0 {
		t.Fatalf("unexpected audio output: mime=%q hasVideo=%v hasAudio=%v path=%q size=%d len=%d", audioFile.MimeType, audioFile.Info.HasVideo, audioFile.Info.HasAudio, audioFile.Path, audioFile.Size, len(audioFile.Data))
	}
}

func TestSendMediaReplyUsesVideoUnder64MBAndDocumentOver64MB(t *testing.T) {
	var sent []command.Reply
	capture := func(_ context.Context, r command.Reply) error {
		sent = append(sent, r)
		return nil
	}

	// 30.8 MB -> playable VideoReply streamed from Path
	smallMF := &mediaFile{
		Path:     "/tmp/31mb.mp4",
		Size:     30800000,
		MimeType: "video/mp4",
		Info:     media.Info{HasVideo: true, Duration: 42, Width: 1080, Height: 1920},
	}
	if err := sendMediaReply(context.Background(), smallMF, "video", "Video by glimerings", "cap", capture); err != nil {
		t.Fatalf("sendMediaReply small: %v", err)
	}
	if len(sent) != 1 || sent[0].Video == nil || sent[0].Video.FilePath != "/tmp/31mb.mp4" || sent[0].Document != nil {
		t.Fatalf("expected VideoReply with FilePath for 30.8MB file, got %+v", sent)
	}

	// 120 MB -> DocumentReply streamed from Path with .mp4 filename
	largeMF := &mediaFile{
		Path:     "/tmp/120mb.mp4",
		Size:     120 << 20,
		MimeType: "video/mp4",
		Info:     media.Info{HasVideo: true, Duration: 180, Width: 1920, Height: 1080},
	}
	if err := sendMediaReply(context.Background(), largeMF, "video", "Big Concert: Full", "cap", capture); err != nil {
		t.Fatalf("sendMediaReply large: %v", err)
	}
	if len(sent) != 2 || sent[1].Document == nil || sent[1].Document.FilePath != "/tmp/120mb.mp4" || sent[1].Document.FileName != "Big Concert- Full.mp4" {
		t.Fatalf("expected DocumentReply for 120MB file, got %+v", sent[1])
	}
}

func TestHandleDownloadPollVoteRevokesMenuAndSendsStatus(t *testing.T) {
	if _, err := exec.LookPath(ytdlpBin); err != nil {
		t.Skip("yt-dlp not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	tmpDir := t.TempDir()
	sampleMP4 := filepath.Join(tmpDir, "sample.mp4")
	genCmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=15:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		sampleMP4,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate sample failed: %v\n%s", err, string(out))
	}
	mp4Bytes, err := os.ReadFile(sampleMP4)
	if err != nil {
		t.Fatalf("read sample mp4: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/clip.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4Bytes)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Poll Flow Clip</title></head><body><video src="/clip.mp4"></video></body></html>`))
		}
	}))
	defer srv.Close()

	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	opts := buildQualityOptions(&ytdlpMeta{
		Title:    "Poll Flow Clip",
		Duration: 1,
		Formats: []ytdlpFormat{
			{FormatID: "0", Ext: "mp4", VideoExt: "mp4"},
		},
	}, maxFileSize)

	pollID := "poll-flow-1"
	dlPollStore.Put(pollID, &dlPollSession{
		Chat:      "123@s.whatsapp.net",
		Requester: "123@s.whatsapp.net",
		URL:       srv.URL + "/watch",
		Title:     "Poll Flow Clip",
		Options:   opts,
	})

	voteMsg := command.Message{
		Chat:   "123@s.whatsapp.net",
		Sender: "123@s.whatsapp.net",
		PollVote: &command.PollVote{
			PollMessageID:  pollID,
			SelectedHashes: [][]byte{opts[0].LabelHash[:]},
		},
	}

	var mu sync.Mutex
	var replies []command.Reply
	err = handleDownloadPollVote(context.Background(), voteMsg, func(_ context.Context, r command.Reply) error {
		mu.Lock()
		replies = append(replies, r)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("handleDownloadPollVote failed: %v", err)
	}
	if len(replies) != 3 {
		t.Fatalf("expected 3 replies (revoke, status, video), got %d: %+v", len(replies), replies)
	}
	if replies[0].RevokeMessageID != pollID {
		t.Fatalf("expected first reply to revoke %q, got %q", pollID, replies[0].RevokeMessageID)
	}
	if !strings.Contains(replies[1].Text, "Downloading") ||
		!strings.Contains(replies[1].Text, "Poll Flow Clip") ||
		!strings.Contains(replies[1].Text, opts[0].Label) {
		t.Fatalf("unexpected downloading status reply: %q", replies[1].Text)
	}
	if replies[2].Video == nil || len(replies[2].Video.Data) == 0 {
		t.Fatalf("expected third reply to contain downloaded video, got %+v", replies[2])
	}

	// Second vote on the same poll must produce zero replies (anti-spam).
	var secondReplies []command.Reply
	err = handleDownloadPollVote(context.Background(), voteMsg, func(_ context.Context, r command.Reply) error {
		secondReplies = append(secondReplies, r)
		return nil
	})
	if err != nil {
		t.Fatalf("second handleDownloadPollVote failed: %v", err)
	}
	if len(secondReplies) != 0 {
		t.Fatalf("expected zero replies on second vote of consumed poll, got %d", len(secondReplies))
	}
}

func TestVideoFormatSelectorAndTruncateOutput(t *testing.T) {
	sel720 := videoFormatSelector(720)
	if !strings.Contains(sel720, "[acodec!=?none]") || !strings.Contains(sel720, "bestvideo[height<=720]+bestaudio") {
		t.Fatalf("expected selector to allow unknown acodec and split HLS fallback, got %q", sel720)
	}
	selBest := videoFormatSelector(0)
	if !strings.Contains(selBest, "bestvideo+bestaudio/best") {
		t.Fatalf("expected best selector fallback, got %q", selBest)
	}

	raw := strings.Join([]string{
		"line1", "line2", "line3", "line4", "line5", "line6", "line7",
		"ERROR: [Pinterest] 123: Requested format is not available",
	}, "\n")
	trimmed := truncateOutput(raw)
	if !strings.Contains(trimmed, "ERROR: [Pinterest]") {
		t.Fatalf("expected truncateOutput to keep trailing ERROR line, got %q", trimmed)
	}
}

func TestSummarizeDownloadError(t *testing.T) {
	t.Setenv("COOKIES_FILE", "")
	t.Setenv("COOKIES_B64", "")

	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "tiktok curl timeout",
			err:  fmt.Errorf("probe failed: exit status 1\n[TikTok] 123: Downloading\nERROR: [TikTok] 123: Unable to download webpage: curl: (28) Connection timed out after 15001 milliseconds"),
			want: "connection timed out (site unreachable or blocked)",
		},
		{
			name: "isp ssl cert block",
			err:  fmt.Errorf("probe failed: exit status 1\nERROR: [TikTok] 123: curl: (60) SSL: certificate subject name '103.99.206.86' does not match target hostname 'www.tiktok.com'"),
			want: "SSL certificate error (site may be blocked on this network)",
		},
		{
			name: "pinterest requested format unavailable",
			err:  fmt.Errorf("yt-dlp failed: exit status 1\n[generic] Extracting URL: https://pin.it/abc\n[Pinterest] 999: Download Pin JSON metadata\nERROR: [Pinterest] 999: Requested format is not available. Use --list-formats"),
			want: "requested quality/format is not available for this link",
		},
		{
			name: "instagram login required without cookies",
			err:  fmt.Errorf("gallery-dl failed: exit status 1\n[instagram][error] Redirect to login page"),
			want: "login or cookies required (set COOKIES_FILE or COOKIES_B64)",
		},
		{
			name: "context deadline",
			err:  context.DeadlineExceeded,
			want: "connection timed out (site unreachable or blocked)",
		},
		{
			name: "generic ERROR line strips extractor prefix and URLs",
			err:  errors.New("yt-dlp failed: exit status 1\n[SomeSite] abc: Downloading page\nERROR: [SomeSite] abc: Video codec requires paid subscription (caused by HTTPError 402). See https://example.com/help"),
			want: "Video codec requires paid subscription",
		},
	}

	for _, tc := range cases {
		got := summarizeDownloadError(tc.err)
		if got != tc.want {
			t.Fatalf("%s: summarizeDownloadError() = %q, want %q", tc.name, got, tc.want)
		}
		if strings.Contains(got, "\n") || strings.Contains(got, "exit status") || strings.Contains(got, "[generic]") {
			t.Fatalf("%s: summary should be concise 1-liner without raw logs, got %q", tc.name, got)
		}
	}
}

func TestDownloadOptionYouTubeClientFallback(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	tmpDir := t.TempDir()
	cookieFile := filepath.Join(tmpDir, "cookies.txt")
	if err := os.WriteFile(cookieFile, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatalf("write dummy cookies: %v", err)
	}
	t.Setenv("COOKIES_FILE", cookieFile)
	t.Setenv("COOKIES_B64", "")
	t.Setenv("BGUTIL_POT_HOME", "/opt/bgutil/server")

	mockMP3 := filepath.Join(tmpDir, "sample.mp3")
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "libmp3lame", mockMP3).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mock mp3: %v\n%s", err, string(out))
	}
	mockMP4 := filepath.Join(tmpDir, "sample.mp4")
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=320x240:d=1", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", mockMP4).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mock mp4: %v\n%s", err, string(out))
	}

	ytURL := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"

	t.Run("first fallback profile bypasses bot check without cookies", func(t *testing.T) {
		mockBin := filepath.Join(tmpDir, "mock-ytdlp-profile1")
		script := fmt.Sprintf(`#!/bin/sh
out=""
has_cookies=0
has_pot=0
is_audio=0
client=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --extract-audio) is_audio=1; shift ;;
    --cookies) has_cookies=1; shift 2 ;;
    --extractor-args)
      case "$2" in
        youtubepot-bgutilscript:*) has_pot=1 ;;
        youtube:player_client=*) client="${2#youtube:player_client=}" ;;
      esac
      shift 2
      ;;
    *) shift ;;
  esac
done
if [ "$has_pot" -ne 1 ]; then
  echo "ERROR: missing bgutil PO token arg" >&2
  exit 1
fi
if [ "$has_cookies" -eq 1 ] || [ "$client" != "android_vr,tv_embedded" ]; then
  echo "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you're not a bot" >&2
  exit 1
fi
if [ "$is_audio" -eq 1 ]; then
  cp %q "${out%%%%.%%(ext)s}.mp3"
else
  cp %q "${out%%%%.%%(ext)s}.mp4"
fi
`, mockMP3, mockMP4)
		if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write mock yt-dlp: %v", err)
		}
		origBin := ytdlpBin
		ytdlpBin = mockBin
		t.Cleanup(func() { ytdlpBin = origBin })

		audioOpt, _ := presetToOption("audio")
		audioMF, err := downloadOption(context.Background(), ytURL, audioOpt)
		if err != nil {
			t.Fatalf("downloadOption audio fallback failed: %v", err)
		}
		audioMF.Close()

		videoOpt, _ := presetToOption("video")
		videoMF, err := downloadOption(context.Background(), ytURL, videoOpt)
		if err != nil {
			t.Fatalf("downloadOption video fallback failed: %v", err)
		}
		videoMF.Close()
	})

	t.Run("second fallback profile recovers after 403 on first profile", func(t *testing.T) {
		mockBin := filepath.Join(tmpDir, "mock-ytdlp-profile2")
		script := fmt.Sprintf(`#!/bin/sh
out=""
has_cookies=0
client=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --cookies) has_cookies=1; shift 2 ;;
    --extractor-args)
      case "$2" in
        youtube:player_client=*) client="${2#youtube:player_client=}" ;;
      esac
      shift 2
      ;;
    *) shift ;;
  esac
done
if [ "$has_cookies" -eq 1 ] || [ -z "$client" ]; then
  echo "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you're not a bot" >&2
  exit 1
fi
if [ "$client" = "android_vr,tv_embedded" ]; then
  echo "ERROR: HTTP Error 403: Forbidden" >&2
  exit 1
fi
if [ "$client" != "mweb,web_embedded,ios" ]; then
  echo "ERROR: unexpected client $client" >&2
  exit 1
fi
cp %q "${out%%%%.%%(ext)s}.mp3"
`, mockMP3)
		if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
			t.Fatalf("write mock yt-dlp: %v", err)
		}
		origBin := ytdlpBin
		ytdlpBin = mockBin
		t.Cleanup(func() { ytdlpBin = origBin })

		audioOpt, _ := presetToOption("audio")
		audioMF, err := downloadOption(context.Background(), ytURL, audioOpt)
		if err != nil {
			t.Fatalf("downloadOption second profile fallback failed: %v", err)
		}
		audioMF.Close()
	})
}

func TestProbeMediaYouTubeClientFallback(t *testing.T) {
	tmpDir := t.TempDir()
	cookieFile := filepath.Join(tmpDir, "cookies.txt")
	if err := os.WriteFile(cookieFile, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatalf("write dummy cookies: %v", err)
	}
	t.Setenv("COOKIES_FILE", cookieFile)
	t.Setenv("COOKIES_B64", "")

	mockBin := filepath.Join(tmpDir, "mock-ytdlp-probe")
	script := `#!/bin/sh
has_cookies=0
client=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --cookies) has_cookies=1; shift 2 ;;
    --extractor-args)
      case "$2" in
        youtube:player_client=*) client="${2#youtube:player_client=}" ;;
      esac
      shift 2
      ;;
    *) shift ;;
  esac
done
if [ "$has_cookies" -eq 1 ] || [ "$client" != "android_vr,tv_embedded" ]; then
  echo "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you're not a bot" >&2
  exit 1
fi
printf '{"title":"Fallback Track","duration":123,"formats":[{"format_id":"18","ext":"mp4","vcodec":"avc1","acodec":"mp4a","height":360,"width":640,"filesize":1048576}]}\n'
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock yt-dlp: %v", err)
	}
	origBin := ytdlpBin
	ytdlpBin = mockBin
	t.Cleanup(func() { ytdlpBin = origBin })

	meta, err := probeMedia(context.Background(), "https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("probeMedia fallback failed: %v", err)
	}
	if meta.Title != "Fallback Track" || len(meta.Formats) != 1 {
		t.Fatalf("unexpected probe metadata: %+v", meta)
	}
}

func TestNetworkArgs_ForceIPv4DefaultAndOptOut(t *testing.T) {
	t.Setenv("MEDIA_FORCE_IPV4", "")
	if got := networkArgs(); len(got) != 1 || got[0] != "--force-ipv4" {
		t.Fatalf("expected [--force-ipv4] by default, got %v", got)
	}

	for _, off := range []string{"false", "0", "no", "off", " FALSE "} {
		t.Setenv("MEDIA_FORCE_IPV4", off)
		if got := networkArgs(); got != nil {
			t.Fatalf("expected nil networkArgs for MEDIA_FORCE_IPV4=%q, got %v", off, got)
		}
	}

	t.Setenv("MEDIA_FORCE_IPV4", "")
	tmpDir := t.TempDir()
	mockBin := filepath.Join(tmpDir, "mock-ytdlp-ipv4")
	script := `#!/bin/sh
has_ipv4=0
for arg in "$@"; do
  if [ "$arg" = "--force-ipv4" ]; then
    has_ipv4=1
  fi
done
if [ "$has_ipv4" -ne 1 ]; then
  echo "ERROR: missing --force-ipv4" >&2
  exit 1
fi
printf '{"title":"IPv4 OK","duration":10,"formats":[{"format_id":"18","ext":"mp4","vcodec":"avc1","acodec":"mp4a","height":360,"width":640,"filesize":12345}]}\n'
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock yt-dlp: %v", err)
	}
	origBin := ytdlpBin
	ytdlpBin = mockBin
	t.Cleanup(func() { ytdlpBin = origBin })

	meta, err := probeMedia(context.Background(), "https://www.instagram.com/share/BAU9JZF8PG")
	if err != nil {
		t.Fatalf("probeMedia expected --force-ipv4, got error: %v", err)
	}
	if meta.Title != "IPv4 OK" {
		t.Fatalf("unexpected probe metadata: %+v", meta)
	}
}
