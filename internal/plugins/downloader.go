package plugins

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/downloader"
)

func init() {
	command.Register(command.Command{
		Name:         "dl",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"download"},
		Category:     "Media",
		Description:  "Download URLs or search YouTube via Poll: !dl <url|query> [audio|video|720p|480p|360p]",
		Handler:      downloadHandler,
	})
	command.Register(command.Command{
		Name:         "play",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"song", "music"},
		Category:     "Media",
		Description:  "Search and download top matching song/audio as MP3: !play <query>",
		Handler:      playHandler,
	})
	command.RegisterPollHandler(handleDownloadPollVote)
}

var dlInstance *downloader.Downloader

func getDownloader() *downloader.Downloader {
	if dlInstance == nil {
		dlInstance = downloader.NewDownloader(30 * time.Second)
	}
	return dlInstance
}

func parseDownloadArgs(args []string) (rawURL string, preset string) {
	for _, arg := range args {
		tok := strings.TrimSpace(arg)
		if tok == "" {
			continue
		}
		if _, isPreset := presetToOption(tok); isPreset && preset == "" {
			preset = strings.ToLower(tok)
			continue
		}
		if rawURL == "" {
			rawURL = tok
		}
	}
	return rawURL, preset
}

func parseDownloadQueryOrURL(args []string) (rawURL, query, preset string) {
	var parts []string
	for _, arg := range args {
		tok := strings.TrimSpace(arg)
		if tok == "" {
			continue
		}
		if _, isPreset := presetToOption(tok); isPreset && preset == "" {
			preset = strings.ToLower(tok)
			continue
		}
		parts = append(parts, tok)
	}
	if len(parts) == 0 {
		return "", "", preset
	}
	if len(parts) == 1 && looksLikeMediaURL(parts[0]) {
		return parts[0], "", preset
	}
	return "", strings.Join(parts, " "), preset
}

func looksLikeMediaURL(tok string) bool {
	low := strings.ToLower(strings.TrimSpace(tok))
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return true
	}
	if strings.ContainsAny(low, " \t\n") {
		return false
	}
	hostPart := low
	if idx := strings.IndexByte(low, '/'); idx >= 0 {
		hostPart = low[:idx]
	}
	return strings.Contains(hostPart, ".") && !strings.HasSuffix(hostPart, ".")
}

func downloadHandler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	rawURL, query, preset := parseDownloadQueryOrURL(args)
	if rawURL == "" && query == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "dl <url or search query>", "Choose a result or format"), guideRow(botPrefix(), "dl <url> 720p", "Download a specific format"))})
	}

	initial := "Preparing download…"
	if query != "" {
		initial = "Searching for matches…"
	}
	return withProgress(ctx, message, reply, "DOWNLOADER", initial, "", func(ctx context.Context, reply command.ReplyFunc) error {
		if query != "" {
			return searchAndSendPoll(ctx, message, query, preset, reply)
		}

		safeURL, err := validateMediaURL(ctx, rawURL)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
		}
		return downloadValidatedURL(ctx, message, safeURL, preset, reply)
	})
}

func playHandler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		if m := urlInText.FindString(message.QuotedText); m != "" {
			query = m
		} else {
			query = strings.TrimSpace(message.QuotedText)
		}
	}
	if query == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "play <song name or lyrics>", "Download the top match as MP3"))})
	}

	targetURL := ""
	if looksLikeMediaURL(query) {
		targetURL = query
	} else if len(args) == 1 {
		if m := urlInText.FindString(query); m != "" {
			targetURL = m
		}
	}

	initial := "Searching for matches…"
	if targetURL != "" {
		initial = "Preparing download…"
	}
	return withProgress(ctx, message, reply, "DOWNLOADER", initial, "", func(ctx context.Context, reply command.ReplyFunc) error {
		if targetURL != "" {
			safeURL, err := validateMediaURL(ctx, targetURL)
			if err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
			}
			return downloadValidatedURL(ctx, message, safeURL, "audio", reply)
		}
		results, err := searchYouTube(ctx, query, 3)
		if err != nil {
			return replyDownloadError(ctx, "ytsearch:"+query, err, reply)
		}

		progressFrom(ctx).update(ctx, "Downloading media…")
		opt, _ := presetToOption("audio")
		var lastErr error
		var lastURL string
		for i, res := range results {
			safeURL, verr := validateMediaURL(ctx, res.URL)
			if verr != nil {
				lastErr = verr
				lastURL = res.URL
				continue
			}
			mf, derr := downloadOption(ctx, safeURL, opt)
			if derr != nil {
				lastErr = derr
				lastURL = safeURL
				if shouldFallbackSearchCandidate(derr) && i+1 < len(results) {
					slog.Warn("play: candidate failed, trying next search result", "index", i, "url", safeURL, "error", derr)
					continue
				}
				break
			}
			defer mf.Close()

			title := strings.TrimSpace(res.Title)
			if title == "" {
				title = hostFallbackTitle(safeURL)
			}
			caption := fmt.Sprintf("%s\n%s · via Sonicos", title, opt.Label)
			return sendMediaReply(ctx, mf, opt.Kind, title, caption, reply)
		}
		return replyDownloadError(ctx, lastURL, lastErr, reply)
	})
}

func searchAndSendPoll(ctx context.Context, message command.Message, query, preset string, reply command.ReplyFunc) error {
	results, err := searchYouTube(ctx, query, 5)
	if err != nil {
		return replyDownloadError(ctx, "ytsearch:"+query, err, reply)
	}
	options := buildSearchPollOptions(results, preset)
	labels := make([]string, len(options))
	for i, opt := range options {
		labels[i] = opt.Label
	}
	session := &dlPollSession{
		StatusID:  progressID(ctx),
		Chat:      message.Chat,
		Requester: message.Sender,
		FromMe:    message.FromMe,
		URL:       "ytsearch:" + query,
		Title:     query,
		Options:   options,
	}
	pollTitle := fmt.Sprintf("🔎 Select result for %q", truncateRunes(query, 64))
	return reply(ctx, command.Reply{
		Poll: &command.PollReply{
			Name:            pollTitle,
			Options:         labels,
			SelectableCount: 1,
			OnSent: func(pollID string) {
				dlPollStore.Put(pollID, session)
			},
		},
	})
}

func downloadValidatedURL(ctx context.Context, message command.Message, safeURL, preset string, reply command.ReplyFunc) error {
	if isProfileFeedURL(safeURL) {
		return reply(ctx, command.Reply{Text: "Profile URLs aren't supported to prevent spam. Send a specific post/reel URL, or use " + botPrefix() + "story <username> for Instagram stories."})
	}
	if socialAPIConfigured() && (isYouTubeURL(safeURL) || isInstagramMediaURL(safeURL)) {
		kind := "video"
		if preset == "audio" || preset == "mp3" || preset == "ytmp3" {
			kind = "audio"
		}
		progressFrom(ctx).update(ctx, "Downloading media…")
		mf, err := downloadFromSocialAPI(ctx, safeURL, kind)
		if err != nil {
			return replyDownloadError(ctx, safeURL, err, reply)
		}
		defer mf.Close()
		title := hostFallbackTitle(safeURL)
		caption := fmt.Sprintf("%s\n%s · via Sonicos", title, strings.ToUpper(kind))
		return sendMediaReply(ctx, mf, kind, title, caption, reply)
	}

	if preset != "" {
		progressFrom(ctx).update(ctx, "Downloading media…")
		opt, _ := presetToOption(preset)
		mf, err := downloadOption(ctx, safeURL, opt)
		if err != nil {
			return replyDownloadError(ctx, safeURL, err, reply)
		}
		defer mf.Close()
		title := hostFallbackTitle(safeURL)
		caption := fmt.Sprintf("%s\n%s · via Sonicos", title, opt.Label)
		return sendMediaReply(ctx, mf, opt.Kind, title, caption, reply)
	}

	if isDirectImageURL(safeURL) {
		mf, err := downloadDirectImage(ctx, safeURL)
		if err != nil {
			return replyDownloadError(ctx, safeURL, err, reply)
		}
		defer mf.Close()
		title := hostFallbackTitle(safeURL)
		return sendGalleryFile(ctx, mf, title, fmt.Sprintf("%s\n📥 via Sonicos", title), reply)
	}

	if isGalleryFirstURL(safeURL) {
		return handleGalleryOrVideoFallback(ctx, message, safeURL, reply)
	}

	meta, err := probeMedia(ctx, safeURL)
	if err == nil {
		return sendVideoPoll(ctx, message, safeURL, meta, reply)
	}

	slog.Warn("yt-dlp probe failed, trying gallery-dl and legacy extractors", "url", safeURL, "error", err)
	if gmeta, gerr := probeGallery(ctx, safeURL); gerr == nil {
		return deliverGalleryMeta(ctx, message, safeURL, gmeta, reply)
	}
	if legacyErr := downloadWithLegacyExtractor(ctx, safeURL, reply); legacyErr == nil {
		return nil
	}
	return replyDownloadError(ctx, safeURL, err, reply)
}

func handleGalleryOrVideoFallback(ctx context.Context, message command.Message, safeURL string, reply command.ReplyFunc) error {
	gmeta, gerr := probeGallery(ctx, safeURL)
	if gerr == nil {
		if len(gmeta.Items) == 1 && gmeta.Items[0].Kind == "video" && !strings.Contains(strings.ToLower(safeURL), "/stories/") {
			if meta, verr := probeMedia(ctx, safeURL); verr == nil {
				return sendVideoPoll(ctx, message, safeURL, meta, reply)
			}
		}
		return deliverGalleryMeta(ctx, message, safeURL, gmeta, reply)
	}

	if !strings.Contains(strings.ToLower(safeURL), "/stories/") {
		if meta, verr := probeMedia(ctx, safeURL); verr == nil {
			return sendVideoPoll(ctx, message, safeURL, meta, reply)
		}
	}
	if legacyErr := downloadWithLegacyExtractor(ctx, safeURL, reply); legacyErr == nil {
		return nil
	}
	return replyDownloadError(ctx, safeURL, gerr, reply)
}

func deliverGalleryMeta(ctx context.Context, message command.Message, safeURL string, gmeta *galleryMeta, reply command.ReplyFunc) error {
	if len(gmeta.Items) == 1 {
		progressFrom(ctx).update(ctx, "Downloading media…")
		files, cleanup, err := downloadGalleryRange(ctx, safeURL, "1")
		if err != nil {
			return replyDownloadError(ctx, safeURL, err, reply)
		}
		defer cleanup()
		caption := fmt.Sprintf("%s\n📥 via Sonicos", gmeta.Title)
		return sendGalleryFile(ctx, files[0], gmeta.Title, caption, reply)
	}
	return sendGalleryPoll(ctx, message, safeURL, gmeta, reply)
}

func sendVideoPoll(ctx context.Context, message command.Message, safeURL string, meta *ytdlpMeta, reply command.ReplyFunc) error {
	options := buildQualityOptions(meta, maxFileSize)
	labels := make([]string, len(options))
	for i, opt := range options {
		labels[i] = opt.Label
	}
	session := &dlPollSession{
		StatusID:  progressID(ctx),
		Chat:      message.Chat,
		Requester: message.Sender,
		FromMe:    message.FromMe,
		URL:       safeURL,
		Title:     meta.Title,
		Options:   options,
	}
	return reply(ctx, command.Reply{
		Poll: &command.PollReply{
			Name:            formatPollTitle(meta.Title, meta.Duration),
			Options:         labels,
			SelectableCount: 1,
			OnSent: func(pollID string) {
				dlPollStore.Put(pollID, session)
			},
		},
	})
}

func sendGalleryPoll(ctx context.Context, message command.Message, safeURL string, gmeta *galleryMeta, reply command.ReplyFunc) error {
	options := buildGalleryPollOptions(gmeta)
	labels := make([]string, len(options))
	for i, opt := range options {
		labels[i] = opt.Label
	}
	session := &dlPollSession{
		StatusID:  progressID(ctx),
		Chat:      message.Chat,
		Requester: message.Sender,
		FromMe:    message.FromMe,
		URL:       safeURL,
		Title:     gmeta.Title,
		Options:   options,
	}
	return reply(ctx, command.Reply{
		Poll: &command.PollReply{
			Name:            formatPollTitle(gmeta.Title, 0),
			Options:         labels,
			SelectableCount: 1,
			OnSent: func(pollID string) {
				dlPollStore.Put(pollID, session)
			},
		},
	})
}

func handleDownloadPollVote(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	if msg.PollVote == nil {
		return nil
	}
	sess, opt, ok := dlPollStore.TryClaim(msg.PollVote.PollMessageID, msg)
	if !ok {
		return nil
	}

	if err := reply(ctx, command.Reply{RevokeMessageID: msg.PollVote.PollMessageID}); err != nil {
		slog.Debug("revoke download poll failed", "error", err)
	}
	initial := fmt.Sprintf("Downloading *%s* · %s…", sess.Title, opt.Label)
	if opt.Kind == "search" && opt.Preset == "" {
		initial = "Checking available formats…"
	} else if !msg.SupportsMessageEdits {
		_ = reply(ctx, command.Reply{Text: command.FormatReply("DOWNLOADER", initial)})
	}
	reply = command.Command{ReplySection: "DOWNLOADER"}.StyleReply(reply)
	return withProgress(ctx, msg, reply, "DOWNLOADER", initial, sess.StatusID, func(ctx context.Context, reply command.ReplyFunc) error {
		if opt.Kind == "search" {

			safeURL, err := validateMediaURL(ctx, opt.SearchURL)
			if err != nil {
				return replyDownloadError(ctx, opt.SearchURL, err, reply)
			}
			return downloadValidatedURL(ctx, msg, safeURL, opt.Preset, reply)
		}

		if opt.Kind == "gallery" {
			files, cleanup, err := downloadGalleryRange(ctx, sess.URL, opt.GalleryRange)

			if err != nil {
				return replyDownloadError(ctx, sess.URL, err, reply)
			}
			defer cleanup()

			return sendGalleryBatch(ctx, sess.Title, opt.Label, files, reply)
		}

		mf, err := downloadOption(ctx, sess.URL, opt)

		if err != nil {
			return replyDownloadError(ctx, sess.URL, err, reply)
		}
		defer mf.Close()

		caption := fmt.Sprintf("%s\n%s · via Sonicos", sess.Title, opt.Label)
		return sendMediaReply(ctx, mf, opt.Kind, sess.Title, caption, reply)
	})
}

func sendGalleryBatch(ctx context.Context, title, label string, files []*mediaFile, reply command.ReplyFunc) error {
	if len(files) == 0 {
		return nil
	}
	if len(files) == 1 {
		caption := fmt.Sprintf("%s\n%s · via Sonicos", title, label)
		if label == "" {
			caption = fmt.Sprintf("%s\n📥 via Sonicos", title)
		}
		return sendGalleryFile(ctx, files[0], title, caption, reply)
	}

	var inlineItems []command.AlbumItem
	var oversized []*mediaFile
	for _, mf := range files {
		isVid := mf.Info.HasVideo || strings.HasPrefix(strings.ToLower(mf.MimeType), "video/")
		if isVid {
			if mf.Size > maxInlineMediaSize {
				oversized = append(oversized, mf)
				continue
			}
			inlineItems = append(inlineItems, command.AlbumItem{
				Kind:     command.MediaVideo,
				Data:     mf.Data,
				FilePath: mf.Path,
				Seconds:  uint32(mf.Info.Duration + 0.5),
				Width:    uint32(mf.Info.Width),
				Height:   uint32(mf.Info.Height),
			})
		} else {
			if mf.Size > maxInlineImageSize {
				oversized = append(oversized, mf)
				continue
			}
			inlineItems = append(inlineItems, command.AlbumItem{
				Kind:     command.MediaImage,
				Data:     mf.Data,
				FilePath: mf.Path,
				MIMEType: mf.MimeType,
			})
		}
	}

	if len(inlineItems) >= 2 {
		capText := fmt.Sprintf("%s\n%d slides · via Sonicos", title, len(inlineItems))
		inlineItems[0].Caption = capText
		if err := reply(ctx, command.Reply{Album: &command.AlbumReply{Items: inlineItems}}); err != nil {
			return err
		}
	} else if len(inlineItems) == 1 {
		// Fall back to sending that single eligible file cleanly.
		for _, mf := range files {
			if mf.Size <= maxInlineImageSize || (mf.Info.HasVideo && mf.Size <= maxInlineMediaSize) {
				if err := sendGalleryFile(ctx, mf, title, fmt.Sprintf("%s\n📥 via Sonicos", title), reply); err != nil {
					return err
				}
				break
			}
		}
	}

	for _, mf := range oversized {
		if err := sendGalleryFile(ctx, mf, title, fmt.Sprintf("%s\n📥 via Sonicos", title), reply); err != nil {
			return err
		}
	}
	return nil
}

func sendMediaReply(ctx context.Context, mf *mediaFile, kind, title, caption string, reply command.ReplyFunc) error {
	if mf.Size > maxInlineMediaSize {
		return reply(ctx, command.Reply{
			Document: &command.DocumentReply{
				Data:     mf.Data,
				FilePath: mf.Path,
				MIMEType: mf.MimeType,
				FileName: buildMediaFileName(title, mf.MimeType, kind),
				Title:    title,
				Caption:  caption,
			},
		})
	}
	if kind == "audio" || (!mf.Info.HasVideo && mf.Info.HasAudio) {
		return reply(ctx, command.Reply{
			Audio: &command.AudioReply{
				Data:     mf.Data,
				FilePath: mf.Path,
				MIMEType: mf.MimeType,
				Seconds:  uint32(mf.Info.Duration + 0.5),
			},
		})
	}
	return reply(ctx, command.Reply{
		Video: &command.VideoReply{
			Data:     mf.Data,
			FilePath: mf.Path,
			Caption:  caption,
			Seconds:  uint32(mf.Info.Duration + 0.5),
			Width:    uint32(mf.Info.Width),
			Height:   uint32(mf.Info.Height),
		},
	})
}

func sanitizeFileNameBase(title, fallback string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			return '-'
		case r < 32:
			return -1
		default:
			return r
		}
	}, strings.TrimSpace(title))
	clean = truncateRunes(clean, 80)
	if clean == "" {
		return fallback
	}
	return clean
}

func buildMediaFileName(title, mimeType, kind string) string {
	ext := ".mp4"
	if kind == "audio" || strings.HasPrefix(strings.ToLower(mimeType), "audio/") {
		ext = ".mp3"
	}
	clean := sanitizeFileNameBase(title, "media")
	if strings.HasSuffix(strings.ToLower(clean), ext) {
		return clean
	}
	return clean + ext
}

func downloadWithLegacyExtractor(ctx context.Context, rawURL string, reply command.ReplyFunc) error {
	dl := getDownloader()
	results, err := dl.Extract(ctx, rawURL)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return fmt.Errorf("no media found")
	}

	var lastErr error
	for _, result := range results {
		if result.URL == "" {
			continue
		}
		if result.Filesize > maxFileSize && result.MediaType == downloader.MediaTypeVideo {
			lastErr = fmt.Errorf("%s is too large", result.Title)
			continue
		}

		mf, err := downloadMedia(ctx, dl, result.URL)
		if err != nil {
			lastErr = err
			continue
		}
		defer mf.Close()

		caption := fmt.Sprintf("%s\n📥 via Sonicos", result.Title)
		switch result.MediaType {
		case downloader.MediaTypeVideo:
			return sendMediaReply(ctx, mf, "video", result.Title, caption, reply)
		case downloader.MediaTypeAudio:
			return sendMediaReply(ctx, mf, "audio", result.Title, caption, reply)
		case downloader.MediaTypeImage:
			return sendGalleryFile(ctx, mf, result.Title, caption, reply)
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no suitable media found")
}

var extractorPrefixRe = regexp.MustCompile(`^\[[^\]]+\]\s*(?:\S+:\s*)?`)

func replyDownloadError(ctx context.Context, mediaURL string, err error, reply command.ReplyFunc) error {
	slog.Error("download failed", "url", mediaURL, "error", err)
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Download failed: %s", summarizeDownloadError(err))})
}

func summarizeDownloadError(err error) string {
	if err == nil {
		return "unknown error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "connection timed out (site unreachable or blocked)"
	}

	raw := strings.TrimSpace(err.Error())
	lower := strings.ToLower(raw)

	switch {
	case strings.Contains(lower, "requires login cookies"):
		return "login or cookies required (set COOKIES_FILE or COOKIES_B64)"
	case strings.Contains(lower, "live streams are not supported"):
		return "live streams are not supported"
	case strings.Contains(lower, "file too large") || strings.Contains(lower, "larger than max-filesize") || strings.Contains(lower, "exceed 2 gb"):
		return "file exceeds the 2 GB WhatsApp limit"
	case strings.Contains(lower, "selected an audio-only stream"):
		return "no video stream available for this quality"
	case strings.Contains(lower, "no downloadable items found") || strings.Contains(lower, "no file downloaded") || strings.Contains(lower, "no media downloaded"):
		return "no downloadable media found at this link"
	case strings.Contains(lower, "url did not return an image"):
		return "URL did not return a valid image"
	case strings.Contains(lower, "non-public ip") || strings.Contains(lower, "could not resolve host"):
		return raw
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "curl: (28)") || strings.Contains(lower, "deadline exceeded"):
		return "connection timed out (site unreachable or blocked)"
	case strings.Contains(lower, "certificate") || strings.Contains(lower, "curl: (60)") || strings.Contains(lower, "ssl:"):
		return "SSL certificate error (site may be blocked on this network)"
	case strings.Contains(lower, "requested format is not available"):
		return "requested quality/format is not available for this link"
	case strings.Contains(lower, "confirm you're not a bot") || strings.Contains(lower, "confirm you’re not a bot") ||
		strings.Contains(lower, "sign in") || strings.Contains(lower, "login") ||
		strings.Contains(lower, "cookies") || strings.Contains(lower, "401") || strings.Contains(lower, "403"):
		if !hasCookiesConfigured() {
			return "login or cookies required (set COOKIES_FILE or COOKIES_B64)"
		}
		return "authentication failed or media is private"
	case strings.Contains(lower, "429") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "rate limit"):
		return "rate limited by the site, try again later"
	case strings.Contains(lower, "unsupported url") || strings.Contains(lower, "no suitable extractor"):
		return "unsupported link or no downloadable media found"
	case strings.Contains(lower, "404") || strings.Contains(lower, "not found") || strings.Contains(lower, "unavailable") || strings.Contains(lower, "removed") || strings.Contains(lower, "does not exist"):
		return "media is unavailable, deleted, or private"
	}

	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if idx := strings.Index(line, "ERROR:"); idx >= 0 {
			msg := cleanCLIErrorLine(line[idx+len("ERROR:"):])
			if msg != "" {
				return msg
			}
		}
	}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || line == "... (truncated)" || strings.HasPrefix(line, "[") {
			continue
		}
		if strings.HasPrefix(line, "probe failed:") || strings.HasPrefix(line, "yt-dlp failed:") || strings.HasPrefix(line, "gallery-dl failed:") {
			if strings.Contains(line, "exit status") {
				continue
			}
		}
		if msg := cleanCLIErrorLine(line); msg != "" {
			return msg
		}
	}
	return "unable to download media from this link"
}

func cleanCLIErrorLine(line string) string {
	s := strings.TrimSpace(line)
	s = extractorPrefixRe.ReplaceAllString(s, "")
	for _, cut := range []string{" (caused by ", " See https://", " See http://", " Use --list-formats"} {
		if idx := strings.Index(s, cut); idx >= 0 {
			s = s[:idx]
		}
	}
	s = strings.TrimSpace(strings.TrimRight(s, ".;:"))
	return truncateRunes(s, 140)
}
