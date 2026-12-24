package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/tapedeck"
)

const (
	ytdlpMaxConcurrent = 3
	dlPollSessionTTL   = 10 * time.Minute
	maxPollLabelRunes  = 100
)

var (
	ytdlpBin      = "yt-dlp"
	ytdlpSem      = make(chan struct{}, ytdlpMaxConcurrent)
	lookupIPAddrs = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

	youtubeFallbackClientProfiles = []string{
		"android_vr,tv_embedded",
		"mweb,web_embedded,ios",
	}
)

func isYouTubeURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	for _, prefix := range []string{"www.", "m.", "music."} {
		host = strings.TrimPrefix(host, prefix)
	}
	return host == "youtube.com" ||
		host == "youtu.be" ||
		host == "youtube-nocookie.com" ||
		host == "googlevideo.com" ||
		strings.HasSuffix(host, ".youtube.com") ||
		strings.HasSuffix(host, ".googlevideo.com")
}

func isYouTubeRetryableOutput(output string) bool {
	low := strings.ToLower(output)
	for _, marker := range []string{
		"confirm you're not a bot",
		"confirm you’re not a bot",
		"sign in",
		"cookies",
		"http error 403",
		"403: forbidden",
		"403 forbidden",
		"http error 401",
		"requested format is not available",
		"po token",
		"failed to extract any player response",
		"page needs to be reloaded",
		"unable to extract",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func shouldFallbackSearchCandidate(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func clearDirEntries(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
	}
}

type ytdlpFormat struct {
	FormatID       string  `json:"format_id"`
	Ext            string  `json:"ext"`
	VideoExt       string  `json:"video_ext"`
	AudioExt       string  `json:"audio_ext"`
	VCodec         string  `json:"vcodec"`
	ACodec         string  `json:"acodec"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	ABR            float64 `json:"abr"`
	TBR            float64 `json:"tbr"`
	Filesize       int64   `json:"filesize"`
	FilesizeApprox int64   `json:"filesize_approx"`
}

type ytdlpMeta struct {
	Title        string                  `json:"title"`
	Channel      string                  `json:"channel"`
	Uploader     string                  `json:"uploader"`
	Thumbnail    string                  `json:"thumbnail"`
	ExtractorKey string                  `json:"extractor_key"`
	Ext          string                  `json:"ext"`
	VCodec       string                  `json:"vcodec"`
	ACodec       string                  `json:"acodec"`
	Width        int                     `json:"width"`
	Height       int                     `json:"height"`
	Duration     float64                 `json:"duration"`
	IsLive       bool                    `json:"is_live"`
	Heatmap      []tapedeck.HeatmapPoint `json:"heatmap"`
	Formats      []ytdlpFormat           `json:"formats"`
}

type dlOption struct {
	Label        string
	LabelHash    [32]byte
	Kind         string // "video", "audio", "gallery", or "search"
	FormatSpec   string
	SortSpec     string
	AudioBitrate string // e.g. "320K", "128K"
	GalleryRange string // e.g. "1-10", "1"
	SearchURL    string
	Preset       string
	EstBytes     int64
}

type ytdlpSearchResult struct {
	ID        string
	Title     string
	URL       string
	Duration  float64
	Channel   string
	Thumbnail string
}

type dlPollSession struct {
	StatusID  string
	Chat      string
	Requester string
	FromMe    bool
	URL       string
	Title     string
	Options   []dlOption
	CreatedAt time.Time
}

type pollSessionStore struct {
	mu       sync.Mutex
	sessions map[string]*dlPollSession
	now      func() time.Time
}

var dlPollStore = &pollSessionStore{
	sessions: make(map[string]*dlPollSession),
	now:      time.Now,
}

func (s *pollSessionStore) pruneLocked(now time.Time) {
	for id, sess := range s.sessions {
		if now.Sub(sess.CreatedAt) > dlPollSessionTTL {
			delete(s.sessions, id)
		}
	}
}

func (s *pollSessionStore) Put(pollID string, sess *dlPollSession) {
	if pollID == "" || sess == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	s.sessions[pollID] = sess
}

func (s *pollSessionStore) Get(pollID string) (*dlPollSession, bool) {
	if pollID == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	sess, ok := s.sessions[pollID]
	return sess, ok
}

// TryClaim verifies chat, requester, and option hash, then atomically consumes
// the poll session so no further votes can trigger additional downloads.
func (s *pollSessionStore) TryClaim(pollID string, msg command.Message) (*dlPollSession, dlOption, bool) {
	if pollID == "" || msg.PollVote == nil {
		return nil, dlOption{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)

	sess, ok := s.sessions[pollID]
	if !ok || sess.Chat != msg.Chat || !sameRequester(sess, msg) {
		return nil, dlOption{}, false
	}
	opt, matched := sess.matchOption(msg.PollVote.SelectedHashes)
	if !matched {
		return nil, dlOption{}, false
	}
	delete(s.sessions, pollID)
	return sess, opt, true
}

func (sess *dlPollSession) matchOption(selectedHashes [][]byte) (dlOption, bool) {
	for _, hash := range selectedHashes {
		if len(hash) != len(dlOption{}.LabelHash) {
			continue
		}
		for _, opt := range sess.Options {
			if string(hash) == string(opt.LabelHash[:]) {
				return opt, true
			}
		}
	}
	return dlOption{}, false
}

func sameRequester(sess *dlPollSession, msg command.Message) bool {
	if sess == nil {
		return false
	}
	if !msg.Group {
		return true
	}
	if msg.FromMe && sess.FromMe {
		return true
	}
	return normalizeJIDUser(msg.Sender) != "" && normalizeJIDUser(msg.Sender) == normalizeJIDUser(sess.Requester)
}

func normalizeJIDUser(jid string) string {
	jid = strings.TrimSpace(jid)
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	return strings.ToLower(jid)
}

func validateMediaURL(ctx context.Context, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("URL is required")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("invalid URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("only http and https URLs are supported")
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return "", fmt.Errorf("URL must include a hostname")
	}
	if isBlockedHostname(host) {
		return "", fmt.Errorf("host %q is not allowed", host)
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		if !isPublicAddr(addr) {
			return "", fmt.Errorf("non-public IP addresses are not allowed")
		}
		return parsed.String(), nil
	}

	// Skip local DNS resolution when an explicit media proxy is configured so
	// ISP-blocked/poisoned domains (e.g. TikTok) are resolved remotely by the proxy.
	if resolveProxyURL(parsed.String()) != "" {
		return parsed.String(), nil
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookupIPAddrs(lookupCtx, host)
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("could not resolve host %q", host)
	}
	for _, addr := range addrs {
		if !isPublicAddr(addr) {
			return "", fmt.Errorf("host %q resolves to a non-public IP address", host)
		}
	}
	return parsed.String(), nil
}

func isBlockedHostname(host string) bool {
	if host == "localhost" || host == "localhost.localdomain" {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func isPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) {
		return false
	}
	return addr.IsGlobalUnicast()
}

func acquireYTDLP(ctx context.Context) (func(), error) {
	select {
	case ytdlpSem <- struct{}{}:
		return func() { <-ytdlpSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func probeMedia(ctx context.Context, mediaURL string) (*ytdlpMeta, error) {
	release, err := acquireYTDLP(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	runProbe := func(includeCookies bool, ytClientProfile string) ([]byte, error) {
		args := []string{"-J", "--no-playlist", "--no-warnings", "--skip-download", "--no-check-formats", "--socket-timeout", "15"}
		if ytClientProfile != "" {
			args = append(args, "--extractor-args", "youtube:player_client="+ytClientProfile)
		}
		if includeCookies {
			args = append(args, cookieArgs()...)
		}
		args = append(args, proxyArgs(mediaURL)...)
		args = append(args, networkArgs()...)
		args = append(args, "--", mediaURL)

		cmd := exec.CommandContext(probeCtx, ytdlpBin, args...)
		return cmd.CombinedOutput()
	}

	output, err := runProbe(true, "")
	if err != nil && !errors.Is(err, context.Canceled) && probeCtx.Err() == nil &&
		isYouTubeURL(mediaURL) && isYouTubeRetryableOutput(string(output)) {
		for _, profile := range youtubeFallbackClientProfiles {
			if probeCtx.Err() != nil {
				break
			}
			fbOut, fbErr := runProbe(false, profile)
			if fbErr == nil {
				output = fbOut
				err = nil
				break
			}
			output = fbOut
			err = fbErr
			if !isYouTubeRetryableOutput(string(fbOut)) {
				break
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("probe failed: %v\n%s", err, truncateOutput(string(output)))
	}

	raw := extractJSONObject(output)
	if len(raw) == 0 {
		return nil, fmt.Errorf("probe returned no metadata")
	}

	var meta ytdlpMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("parse metadata failed: %w", err)
	}
	if meta.IsLive {
		return nil, fmt.Errorf("live streams are not supported")
	}
	if strings.TrimSpace(meta.Title) == "" {
		meta.Title = hostFallbackTitle(mediaURL)
	}
	return &meta, nil
}

func extractJSONObject(b []byte) []byte {
	start := strings.IndexByte(string(b), '{')
	end := strings.LastIndexByte(string(b), '}')
	if start < 0 || end <= start {
		return nil
	}
	return b[start : end+1]
}

func hostFallbackTitle(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "Media"
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func isVideoExt(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case "mp4", "webm", "mkv", "mov", "m4v", "flv", "avi", "3gp", "ts":
		return true
	default:
		return false
	}
}

func isAudioExt(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case "mp3", "m4a", "aac", "opus", "ogg", "oga", "wav", "flac", "weba":
		return true
	default:
		return false
	}
}

func formatHasVideo(f ytdlpFormat) bool {
	if strings.EqualFold(f.VCodec, "none") {
		return false
	}
	if f.VCodec != "" || f.Height > 0 || f.Width > 0 {
		return true
	}
	if f.VideoExt != "" && !strings.EqualFold(f.VideoExt, "none") {
		return true
	}
	if !strings.EqualFold(f.VideoExt, "none") && isVideoExt(f.Ext) {
		return true
	}
	return false
}

// formatResolution returns the shorter video edge (standard 360p/720p/1080p label basis),
// so portrait Reels (e.g. 720x1280 or 1080x1920) resolve to 720/1080 like landscape videos.
func formatResolution(f ytdlpFormat) int {
	if f.Width > 0 && f.Height > 0 {
		if f.Width < f.Height {
			return f.Width
		}
		return f.Height
	}
	if f.Height > 0 {
		return f.Height
	}
	return f.Width
}

func formatHasAudio(f ytdlpFormat) bool {
	if strings.EqualFold(f.ACodec, "none") {
		return false
	}
	if f.ACodec != "" {
		return true
	}
	if f.AudioExt != "" && !strings.EqualFold(f.AudioExt, "none") {
		return true
	}
	return !strings.EqualFold(f.AudioExt, "none") && isAudioExt(f.Ext)
}

func estimateFormatBytes(f ytdlpFormat, duration float64) int64 {
	if f.Filesize > 0 {
		return f.Filesize
	}
	if f.FilesizeApprox > 0 {
		return f.FilesizeApprox
	}
	rate := f.TBR
	if rate <= 0 {
		rate = f.ABR
	}
	if rate > 0 && duration > 0 {
		return int64((rate * 1000 / 8) * duration)
	}
	return 0
}

func estimateBestAudioBytes(formats []ytdlpFormat, duration float64) int64 {
	var best int64
	for _, f := range formats {
		if !formatHasAudio(f) || formatHasVideo(f) {
			continue
		}
		est := estimateFormatBytes(f, duration)
		if est > 0 && (best == 0 || est < best) {
			best = est
		}
	}
	if best == 0 && duration > 0 {
		best = int64(duration * 128000 / 8)
	}
	return best
}

func makeOption(label, kind, formatSpec, sortSpec, audioBitrate string, estBytes int64) dlOption {
	label = truncateRunes(strings.TrimSpace(label), maxPollLabelRunes)
	return dlOption{
		Label:        label,
		LabelHash:    sha256.Sum256([]byte(label)),
		Kind:         kind,
		FormatSpec:   formatSpec,
		SortSpec:     sortSpec,
		AudioBitrate: audioBitrate,
		EstBytes:     estBytes,
	}
}

func videoFormatSelector(maxRes int) string {
	if maxRes > 0 {
		return fmt.Sprintf(
			"bestvideo[height<=%[1]d][vcodec^=avc]+bestaudio[acodec^=mp4a]/"+
				"bestvideo[width<=%[1]d][vcodec^=avc]+bestaudio[acodec^=mp4a]/"+
				"bestvideo[height<=%[1]d][vcodec^=avc]+bestaudio[acodec!=?none]/"+
				"bestvideo[width<=%[1]d][vcodec^=avc]+bestaudio[acodec!=?none]/"+
				"best[height<=%[1]d][vcodec^=avc]/"+
				"best[width<=%[1]d][vcodec^=avc]/"+
				"bestvideo[height<=%[1]d][vcodec!=?none]+bestaudio[acodec!=?none]/"+
				"bestvideo[height<=%[1]d]+bestaudio/"+
				"bestvideo[width<=%[1]d][vcodec!=?none]+bestaudio[acodec!=?none]/"+
				"bestvideo[width<=%[1]d]+bestaudio/"+
				"best[height<=%[1]d]/best[width<=%[1]d]/best",
			maxRes,
		)
	}
	return "bestvideo[vcodec^=avc]+bestaudio[acodec^=mp4a]/" +
		"bestvideo[vcodec^=avc]+bestaudio[acodec!=?none]/" +
		"best[vcodec^=avc]/" +
		"bestvideo[vcodec!=?none]+bestaudio[acodec!=?none]/" +
		"bestvideo+bestaudio/" +
		"best"
}

func buildQualityOptions(meta *ytdlpMeta, maxBytes int64) []dlOption {
	if meta == nil {
		meta = &ytdlpMeta{}
	}
	if maxBytes <= 0 {
		maxBytes = maxFileSize
	}

	formats := meta.Formats
	if len(formats) == 0 && (meta.Height > 0 || meta.Width > 0 || (meta.VCodec != "" && !strings.EqualFold(meta.VCodec, "none")) || isVideoExt(meta.Ext)) {
		formats = []ytdlpFormat{{
			Ext:    meta.Ext,
			VCodec: meta.VCodec,
			ACodec: meta.ACodec,
			Width:  meta.Width,
			Height: meta.Height,
		}}
	}

	hasVideo := false
	hasRes := false
	for _, f := range formats {
		if formatHasVideo(f) {
			hasVideo = true
			if formatResolution(f) > 0 {
				hasRes = true
			}
		}
	}

	var videoOpts []dlOption
	if hasVideo {
		audioBytes := estimateBestAudioBytes(formats, meta.Duration)
		tiers := []struct {
			maxH   int
			minH   int
			label  string
			selCap int
		}{
			{100000, 1080, "Best (HD+)", 0},
			{1080, 720, "1080p", 1080},
			{720, 480, "720p", 720},
			{480, 360, "480p", 480},
			{360, 0, "360p", 360},
		}

		if hasRes {
			var allTierOpts []dlOption
			for _, tier := range tiers {
				var minEst int64
				matched := false
				for _, f := range formats {
					if !formatHasVideo(f) {
						continue
					}
					res := formatResolution(f)
					if res <= tier.minH || res > tier.maxH {
						continue
					}
					matched = true
					est := estimateFormatBytes(f, meta.Duration)
					if est > 0 && !formatHasAudio(f) {
						est += audioBytes
					}
					if est > 0 && (minEst == 0 || est < minEst) {
						minEst = est
					}
				}
				if !matched {
					continue
				}
				label := "🎬 Video · " + tier.label
				if minEst > 0 {
					label = fmt.Sprintf("🎬 Video · %s (~%s)", tier.label, formatSize(minEst))
				}
				sortSpec := "vcodec:h264,acodec:aac,ext:mp4:m4a"
				if tier.selCap > 0 {
					sortSpec = fmt.Sprintf("vcodec:h264,acodec:aac,res:%d,ext:mp4:m4a", tier.selCap)
				}
				opt := makeOption(
					label,
					"video",
					videoFormatSelector(tier.selCap),
					sortSpec,
					"",
					minEst,
				)
				allTierOpts = append(allTierOpts, opt)
				if minEst == 0 || minEst <= maxBytes {
					videoOpts = append(videoOpts, opt)
				}
			}
			// Keep the smallest tier if every estimate exceeded maxBytes so the user still has a video choice.
			if len(videoOpts) == 0 && len(allTierOpts) > 0 {
				videoOpts = append(videoOpts, allTierOpts[len(allTierOpts)-1])
			}
		}

		if len(videoOpts) == 0 {
			var bestEst int64
			for _, f := range formats {
				if !formatHasVideo(f) {
					continue
				}
				est := estimateFormatBytes(f, meta.Duration)
				if est > 0 && !formatHasAudio(f) {
					est += audioBytes
				}
				if est > 0 && (bestEst == 0 || est < bestEst) {
					bestEst = est
				}
			}
			label := "🎬 Video · Best"
			if bestEst > 0 {
				label = fmt.Sprintf("🎬 Video · Best (~%s)", formatSize(bestEst))
			}
			videoOpts = append(videoOpts, makeOption(
				label,
				"video",
				videoFormatSelector(0),
				"vcodec:h264,acodec:aac,ext:mp4:m4a",
				"",
				bestEst,
			))
		}
	}

	opts := append([]dlOption(nil), videoOpts...)

	est320 := int64(0)
	est128 := int64(0)
	if meta.Duration > 0 {
		est320 = int64(meta.Duration * 320000 / 8)
		est128 = int64(meta.Duration * 128000 / 8)
	}
	highLabel := "🎵 Audio · MP3 High (320k)"
	if est320 > 0 {
		highLabel = fmt.Sprintf("🎵 Audio · MP3 High (~%s)", formatSize(est320))
	}
	compactLabel := "🎵 Audio · MP3 Compact (128k)"
	if est128 > 0 {
		compactLabel = fmt.Sprintf("🎵 Audio · MP3 Compact (~%s)", formatSize(est128))
	}
	opts = append(opts,
		makeOption(highLabel, "audio", "bestaudio/best", "", "320K", est320),
		makeOption(compactLabel, "audio", "bestaudio/best", "", "128K", est128),
	)
	return deduplicateOptions(opts)
}

func deduplicateOptions(opts []dlOption) []dlOption {
	seen := make(map[string]bool, len(opts))
	out := make([]dlOption, 0, len(opts))
	for _, opt := range opts {
		if seen[opt.Label] {
			continue
		}
		seen[opt.Label] = true
		out = append(out, opt)
	}
	return out
}

func searchYouTube(ctx context.Context, query string, maxResults int) ([]ytdlpSearchResult, error) {
	if maxResults <= 0 || maxResults > 5 {
		maxResults = 5
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("empty search query")
	}
	release, err := acquireYTDLP(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	searchCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	searchQuery := fmt.Sprintf("ytsearch%d:%s", maxResults, query)
	runSearch := func(includeCookies bool) ([]byte, error) {
		args := []string{
			"-J", "--flat-playlist", "--no-warnings", "--skip-download",
			"--no-check-formats", "--socket-timeout", "15",
		}
		if includeCookies {
			args = append(args, cookieArgs()...)
		}
		args = append(args, proxyArgs("https://www.youtube.com")...)
		args = append(args, networkArgs()...)
		args = append(args, "--", searchQuery)

		cmd := exec.CommandContext(searchCtx, ytdlpBin, args...)
		return cmd.CombinedOutput()
	}

	output, err := runSearch(true)
	if err != nil && hasCookiesConfigured() && !errors.Is(err, context.Canceled) &&
		searchCtx.Err() == nil && isYouTubeRetryableOutput(string(output)) {
		if fbOut, fbErr := runSearch(false); fbErr == nil {
			output = fbOut
			err = nil
		} else {
			output = fbOut
			err = fbErr
		}
	}
	if err != nil {
		return nil, fmt.Errorf("search failed: %v\n%s", err, truncateOutput(string(output)))
	}

	raw := extractJSONObject(output)
	if len(raw) == 0 {
		return nil, fmt.Errorf("no search results returned")
	}

	var parsed struct {
		Entries []struct {
			ID         string  `json:"id"`
			URL        string  `json:"url"`
			WebpageURL string  `json:"webpage_url"`
			Title      string  `json:"title"`
			Duration   float64 `json:"duration"`
			Channel    string  `json:"channel"`
			Uploader   string  `json:"uploader"`
			Thumbnail  string  `json:"thumbnail"`
			LiveStatus string  `json:"live_status"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse search results: %w", err)
	}

	var results []ytdlpSearchResult
	for _, e := range parsed.Entries {
		if e.LiveStatus == "is_live" || strings.TrimSpace(e.Title) == "" {
			continue
		}
		watchURL := strings.TrimSpace(e.WebpageURL)
		if watchURL == "" {
			if strings.HasPrefix(e.URL, "http://") || strings.HasPrefix(e.URL, "https://") {
				watchURL = e.URL
			} else if strings.TrimSpace(e.ID) != "" {
				watchURL = "https://www.youtube.com/watch?v=" + strings.TrimSpace(e.ID)
			}
		}
		if watchURL == "" {
			continue
		}
		ch := strings.TrimSpace(e.Channel)
		if ch == "" {
			ch = strings.TrimSpace(e.Uploader)
		}
		results = append(results, ytdlpSearchResult{
			ID:        strings.TrimSpace(e.ID),
			Title:     strings.TrimSpace(e.Title),
			URL:       watchURL,
			Duration:  e.Duration,
			Channel:   ch,
			Thumbnail: strings.TrimSpace(e.Thumbnail),
		})
		if len(results) >= maxResults {
			break
		}
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no matching tracks found")
	}
	return results, nil
}

func buildSearchPollOptions(results []ytdlpSearchResult, preset string) []dlOption {
	opts := make([]dlOption, 0, len(results))
	for i, r := range results {
		dur := ""
		if r.Duration > 0 {
			dur = " (" + formatDuration(r.Duration) + ")"
		}
		prefix := fmt.Sprintf("%d. ", i+1)
		titleMax := maxPollLabelRunes - len([]rune(prefix)) - len([]rune(dur))
		label := prefix + truncateRunes(r.Title, titleMax) + dur
		opt := makeOption(label, "search", "", "", "", 0)
		opt.SearchURL = r.URL
		opt.Preset = preset
		opts = append(opts, opt)
	}
	return deduplicateOptions(opts)
}

func presetToOption(preset string) (dlOption, bool) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "audio", "mp3":
		return makeOption("🎵 Audio · MP3", "audio", "bestaudio/best", "", "0", 0), true
	case "video", "mp4", "best":
		return makeOption("🎬 Video · Best", "video",
			videoFormatSelector(720),
			"vcodec:h264,acodec:aac,res:720,ext:mp4:m4a", "", 0), true
	case "1080p", "1080":
		return makeOption("🎬 Video · 1080p", "video",
			videoFormatSelector(1080),
			"vcodec:h264,acodec:aac,res:1080,ext:mp4:m4a", "", 0), true
	case "720p", "720":
		return makeOption("🎬 Video · 720p", "video",
			videoFormatSelector(720),
			"vcodec:h264,acodec:aac,res:720,ext:mp4:m4a", "", 0), true
	case "480p", "480":
		return makeOption("🎬 Video · 480p", "video",
			videoFormatSelector(480),
			"vcodec:h264,acodec:aac,res:480,ext:mp4:m4a", "", 0), true
	case "360p", "360":
		return makeOption("🎬 Video · 360p", "video",
			videoFormatSelector(360),
			"vcodec:h264,acodec:aac,res:360,ext:mp4:m4a", "", 0), true
	default:
		return dlOption{}, false
	}
}

func downloadOption(ctx context.Context, mediaURL string, opt dlOption) (*mediaFile, error) {
	if socialAPIConfigured() && (isYouTubeURL(mediaURL) || isInstagramMediaURL(mediaURL)) && (opt.Kind == "audio" || opt.Kind == "video") {
		return downloadFromSocialAPI(ctx, mediaURL, opt.Kind)
	}
	release, err := acquireYTDLP(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	tmpDir, err := os.MkdirTemp("", "sonicos-ytdlp-*")
	if err != nil {
		return nil, err
	}

	outputTemplate := filepath.Join(tmpDir, "media.%(ext)s")
	requestedFormat := opt.FormatSpec
	if requestedFormat == "" {
		if opt.Kind == "audio" {
			requestedFormat = "bestaudio/best"
		} else {
			requestedFormat = videoFormatSelector(720)
		}
	}

	runDownload := func(formatSpec, sortSpec string, includeCookies bool, ytClientProfile string) ([]byte, error) {
		clearDirEntries(tmpDir)

		var args []string
		if opt.Kind == "audio" {
			bitrate := opt.AudioBitrate
			if bitrate == "" {
				bitrate = "0"
			}
			args = append(args,
				"-f", formatSpec,
				"--extract-audio",
				"--audio-format", "mp3",
				"--audio-quality", bitrate,
				"--postprocessor-args", "ExtractAudio+ffmpeg:-threads 0",
			)
		} else {
			args = append(args, "-f", formatSpec)
			if sortSpec != "" {
				args = append(args, "-S", sortSpec)
			}
			args = append(args,
				"--merge-output-format", "mp4",
				"--postprocessor-args", "Merger+ffmpeg:-movflags +faststart",
			)
		}

		args = append(args,
			"-o", outputTemplate,
			"--no-playlist",
			"--playlist-items", "1",
			"--match-filter", "!is_live",
			"--no-warnings",
			"--max-filesize", "2G",
			"-N", "4",
			"--socket-timeout", "15",
			"--no-part",
		)
		if ytClientProfile != "" {
			args = append(args, "--extractor-args", "youtube:player_client="+ytClientProfile)
		}
		if includeCookies {
			args = append(args, cookieArgs()...)
		}
		args = append(args, proxyArgs(mediaURL)...)
		args = append(args, networkArgs()...)
		args = append(args, "--", mediaURL)

		cmd := exec.CommandContext(ctx, ytdlpBin, args...)
		cmd.Dir = tmpDir
		return cmd.CombinedOutput()
	}

	output, err := runDownload(requestedFormat, opt.SortSpec, true, "")
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}

		if isYouTubeURL(mediaURL) && isYouTubeRetryableOutput(string(output)) {
			for _, profile := range youtubeFallbackClientProfiles {
				if ctx.Err() != nil {
					break
				}
				fbFormat := requestedFormat
				fbSort := opt.SortSpec
				if opt.Kind != "audio" && strings.Contains(string(output), "Requested format is not available") {
					fbFormat = "bestvideo+bestaudio/best"
					fbSort = ""
				}
				fbOut, fbErr := runDownload(fbFormat, fbSort, false, profile)
				if fbErr == nil {
					output = fbOut
					err = nil
					break
				}
				if opt.Kind != "audio" && strings.Contains(string(fbOut), "Requested format is not available") && fbFormat != "bestvideo+bestaudio/best" {
					fbOut2, fbErr2 := runDownload("bestvideo+bestaudio/best", "", false, profile)
					if fbErr2 == nil {
						output = fbOut2
						err = nil
						break
					}
					fbOut = fbOut2
					fbErr = fbErr2
				}
				output = fbOut
				err = fbErr
			}
		} else if opt.Kind != "audio" && strings.Contains(string(output), "Requested format is not available") {
			fbOut, fbErr := runDownload("bestvideo+bestaudio/best", "", true, "")
			if fbErr == nil {
				output = fbOut
				err = nil
			} else {
				output = fbOut
				err = fbErr
			}
		}

		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("yt-dlp failed: %v\n%s", err, truncateOutput(string(output)))
		}
	}

	path, err := firstMediaFile(tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	mimeType := "video/mp4"
	if opt.Kind == "audio" {
		mimeType = "audio/mpeg"
	}
	mf, ferr := finalizeMediaChecked(ctx, path, mimeType, opt.Kind == "video")
	if ferr != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, ferr
	}
	mf.cleanup = func() { _ = os.RemoveAll(tmpDir) }
	return mf, nil
}

func firstMediaFile(dir string) (string, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("failed to read downloaded file: %w", err)
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		name := f.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".part") ||
			strings.HasSuffix(lower, ".ytdl") ||
			strings.HasSuffix(lower, ".info.json") ||
			strings.HasSuffix(lower, ".temp") {
			continue
		}
		return filepath.Join(dir, name), nil
	}
	return "", fmt.Errorf("no file downloaded (file may exceed 2 GB limit)")
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func formatDuration(seconds float64) string {
	total := int(seconds + 0.5)
	if total <= 0 {
		return ""
	}
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

func formatPollTitle(title string, duration float64) string {
	clean := strings.TrimSpace(title)
	if clean == "" {
		clean = "Media"
	}
	dur := formatDuration(duration)
	if dur != "" {
		suffix := fmt.Sprintf(" (%s)", dur)
		return "📥 " + truncateRunes(clean, 80) + suffix
	}
	return "📥 " + truncateRunes(clean, 80)
}
