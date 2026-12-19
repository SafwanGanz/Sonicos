package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/media"
)

const (
	maxGalleryItems    = 10
	maxInlineImageSize = 16 << 20 // 16 MiB
)

var (
	galleryBin       = "gallery-dl"
	igUsernameRegexp = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)
)

type galleryItem struct {
	Index     int
	URL       string
	Extension string
	Kind      string // "image" or "video"
	Filename  string
}

type galleryMeta struct {
	Title string
	Items []galleryItem
}

func isProfileFeedURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m."))
	trimmedPath := strings.Trim(u.Path, "/")
	if trimmedPath == "" {
		return false
	}
	segs := strings.Split(trimmedPath, "/")

	switch host {
	case "instagram.com":
		first := strings.ToLower(segs[0])
		switch first {
		case "p", "reel", "reels", "tv", "stories", "s", "share", "explore":
			return false
		default:
			return len(segs) <= 2 && (len(segs) == 1 || segs[1] == "reels" || segs[1] == "tagged")
		}
	case "tiktok.com":
		return len(segs) == 1 && strings.HasPrefix(segs[0], "@")
	case "x.com", "twitter.com":
		return len(segs) == 1 && segs[0] != "i" && segs[0] != "explore" && segs[0] != "home"
	default:
		return false
	}
}

func normalizeStoryTarget(arg string) (string, error) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return "", fmt.Errorf("usage: !story <instagram_username_or_url>")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid URL: %w", err)
		}
		host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m."))
		if host != "instagram.com" {
			return "", fmt.Errorf("please provide an Instagram story URL or username")
		}
		return u.String(), nil
	}

	username := strings.TrimPrefix(trimmed, "@")
	username = strings.Trim(username, "/")
	if !igUsernameRegexp.MatchString(username) || strings.Contains(username, "..") {
		return "", fmt.Errorf("invalid Instagram username %q", arg)
	}
	return fmt.Sprintf("https://www.instagram.com/stories/%s/", username), nil
}

func isGalleryFirstURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m."))
	p := strings.ToLower(u.Path)
	switch host {
	case "instagram.com":
		return strings.HasPrefix(p, "/stories/") || strings.HasPrefix(p, "/p/") || strings.HasPrefix(p, "/s/")
	case "pinterest.com", "pin.it":
		return true
	case "reddit.com", "old.reddit.com":
		return strings.Contains(p, "/gallery/")
	default:
		return false
	}
}

func isDirectImageURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".avif":
		return true
	default:
		return false
	}
}

func isImageExt(ext string) bool {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), ".")) {
	case "jpg", "jpeg", "png", "webp", "gif", "bmp", "avif":
		return true
	default:
		return false
	}
}

func downloadDirectImage(ctx context.Context, imageURL string) (*mediaFile, error) {
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if _, err := validateMediaURL(req.Context(), req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
	if proxyStr := resolveProxyURL(imageURL); proxyStr != "" {
		if parsedProxy, err := url.Parse(proxyStr); err == nil {
			client.Transport = &http.Transport{Proxy: http.ProxyURL(parsedProxy)}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image download failed with status: %d", resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp("", "sonicos-img-*")
	if err != nil {
		return nil, err
	}

	ext := strings.ToLower(path.Ext(resp.Request.URL.Path))
	if !isImageExt(ext) {
		ext = ".jpg"
	}
	outPath := filepath.Join(tmpDir, "image"+ext)
	out, err := os.Create(outPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}

	written, err := io.Copy(out, io.LimitReader(resp.Body, maxFileSize+1))
	if closeErr := out.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if written == 0 {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("downloaded image is empty")
	}
	if written > maxFileSize {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("file too large (%s, max 2 GB)", formatSize(written))
	}

	mimeType := detectImageMime(outPath, resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(mimeType, "image/") {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("URL did not return an image (got %s)", mimeType)
	}

	var data []byte
	if written <= maxRAMReadSize {
		data, err = os.ReadFile(outPath)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
	}

	return &mediaFile{
		Data:     data,
		Path:     outPath,
		Size:     written,
		MimeType: mimeType,
		Info:     media.Info{},
		cleanup:  func() { _ = os.RemoveAll(tmpDir) },
	}, nil
}

func detectImageMime(filePath, headerCT string) string {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(headerCT, ";")[0]))
	if strings.HasPrefix(ct, "image/") {
		return ct
	}
	f, err := os.Open(filePath)
	if err == nil {
		defer f.Close()
		var buf [512]byte
		n, _ := io.ReadFull(f, buf[:])
		if n > 0 {
			sniffed := http.DetectContentType(buf[:n])
			if strings.HasPrefix(sniffed, "image/") {
				return sniffed
			}
		}
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/jpeg"
	}
}

func isAuthErrorOutput(out string) bool {
	lower := strings.ToLower(out)
	for _, needle := range []string{
		"login", "auth", "401", "403", "cookies", "sign in", "logged in", "private",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func formatGalleryError(err error, output string) error {
	if isAuthErrorOutput(output) && !hasCookiesConfigured() {
		return fmt.Errorf("this post/story requires login cookies. Set COOKIES_FILE or COOKIES_B64 in .env and restart SonicOS")
	}
	return fmt.Errorf("gallery-dl failed: %v\n%s", err, truncateOutput(output))
}

func probeGallery(ctx context.Context, mediaURL string) (*galleryMeta, error) {
	release, err := acquireYTDLP(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"-J", "--range", fmt.Sprintf("1-%d", maxGalleryItems)}
	args = append(args, cookieArgs()...)
	args = append(args, proxyArgs(mediaURL)...)
	args = append(args, networkArgs()...)
	args = append(args, "--", mediaURL)

	cmd := exec.CommandContext(probeCtx, galleryBin, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, formatGalleryError(err, string(output))
	}

	meta, err := parseGalleryJSON(output, hostFallbackTitle(mediaURL))
	if err != nil {
		return nil, err
	}
	if len(meta.Items) == 0 {
		return nil, fmt.Errorf("no downloadable items found")
	}
	return meta, nil
}

func parseGalleryJSON(raw []byte, fallbackTitle string) (*galleryMeta, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("gallery probe returned no output")
	}

	var tuples [][]json.RawMessage
	if trimmed[0] == '[' {
		var nested [][]json.RawMessage
		if err := json.Unmarshal(trimmed, &nested); err == nil {
			// Check whether trimmed was a single tuple ([3, "url", {...}]) vs list of tuples ([[2, {...}], ...]).
			if len(nested) > 0 {
				var firstCode int
				if err2 := json.Unmarshal(nested[0][0], &firstCode); err2 == nil {
					tuples = nested
				}
			}
		}
		if len(tuples) == 0 {
			var single []json.RawMessage
			if err := json.Unmarshal(trimmed, &single); err == nil && len(single) >= 2 {
				var code int
				if err2 := json.Unmarshal(single[0], &code); err2 == nil {
					tuples = [][]json.RawMessage{single}
				}
			}
		}
	}

	if len(tuples) == 0 {
		for _, line := range bytes.Split(trimmed, []byte{'\n'}) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 || line[0] != '[' {
				continue
			}
			var single []json.RawMessage
			if err := json.Unmarshal(line, &single); err == nil && len(single) >= 2 {
				tuples = append(tuples, single)
			}
		}
	}

	if len(tuples) == 0 {
		return nil, fmt.Errorf("could not parse gallery-dl metadata")
	}

	meta := &galleryMeta{Title: fallbackTitle}
	for _, tuple := range tuples {
		if len(tuple) < 2 {
			continue
		}
		var code int
		if err := json.Unmarshal(tuple[0], &code); err != nil {
			continue
		}
		switch code {
		case 2:
			var info map[string]any
			if err := json.Unmarshal(tuple[1], &info); err == nil {
				if title := extractGalleryTitle(info); title != "" {
					meta.Title = title
				}
			}
		case 3:
			if len(tuple) < 3 {
				continue
			}
			var itemURL string
			if err := json.Unmarshal(tuple[1], &itemURL); err != nil || itemURL == "" {
				continue
			}
			var info map[string]any
			_ = json.Unmarshal(tuple[2], &info)
			if meta.Title == fallbackTitle {
				if title := extractGalleryTitle(info); title != "" {
					meta.Title = title
				}
			}
			ext := stringField(info, "extension")
			if ext == "" {
				if parsed, perr := url.Parse(itemURL); perr == nil {
					ext = strings.TrimPrefix(strings.ToLower(path.Ext(parsed.Path)), ".")
				}
			}
			kind := "image"
			if isVideoExt(ext) || strings.HasPrefix(strings.ToLower(itemURL), "ytdl:") || strings.EqualFold(ext, "m3u8") || strings.EqualFold(ext, "mpd") {
				kind = "video"
			}
			meta.Items = append(meta.Items, galleryItem{
				Index:     len(meta.Items) + 1,
				URL:       itemURL,
				Extension: ext,
				Kind:      kind,
				Filename:  stringField(info, "filename"),
			})
			if len(meta.Items) >= maxGalleryItems {
				return meta, nil
			}
		}
	}
	return meta, nil
}

func extractGalleryTitle(info map[string]any) string {
	for _, key := range []string{"title", "description", "caption", "fullname", "username"} {
		if v := stringField(info, key); v != "" {
			line := strings.Split(v, "\n")[0]
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func downloadGalleryRange(ctx context.Context, mediaURL, rangeSpec string) ([]*mediaFile, func(), error) {
	release, err := acquireYTDLP(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()

	tmpDir, err := os.MkdirTemp("", "sonicos-gdl-*")
	if err != nil {
		return nil, nil, err
	}

	if strings.TrimSpace(rangeSpec) == "" {
		rangeSpec = fmt.Sprintf("1-%d", maxGalleryItems)
	}

	args := []string{
		"--range", rangeSpec,
		"-D", tmpDir,
		"-f", "{num:02}.{extension}",
	}
	args = append(args, cookieArgs()...)
	args = append(args, proxyArgs(mediaURL)...)
	args = append(args, networkArgs()...)
	args = append(args, "--", mediaURL)

	cmd := exec.CommandContext(ctx, galleryBin, args...)
	cmd.Dir = tmpDir
	output, err := cmd.CombinedOutput()
	if err != nil && !errors.Is(err, context.Canceled) {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, formatGalleryError(err, string(output))
	}
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, err
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, fmt.Errorf("read downloaded gallery directory: %w", err)
	}

	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasSuffix(lower, ".part") ||
			strings.HasSuffix(lower, ".ytdl") ||
			strings.HasSuffix(lower, ".json") ||
			strings.HasSuffix(lower, ".temp") {
			continue
		}
		paths = append(paths, filepath.Join(tmpDir, e.Name()))
	}
	sort.Strings(paths)

	if len(paths) == 0 {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, fmt.Errorf("no media downloaded")
	}

	var files []*mediaFile
	for _, p := range paths {
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
		if isVideoExt(ext) {
			mf, ferr := finalizeMediaChecked(ctx, p, "video/mp4", true)
			if ferr != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, nil, ferr
			}
			files = append(files, mf)
			continue
		}

		st, serr := os.Stat(p)
		if serr != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, nil, serr
		}
		size := st.Size()
		if size == 0 || size > maxFileSize {
			continue
		}
		var data []byte
		if size <= maxRAMReadSize {
			data, err = os.ReadFile(p)
			if err != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, nil, err
			}
		}
		files = append(files, &mediaFile{
			Data:     data,
			Path:     p,
			Size:     size,
			MimeType: detectImageMime(p, ""),
			Info:     media.Info{},
		})
	}

	if len(files) == 0 {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, fmt.Errorf("no valid media files downloaded")
	}
	return files, func() { _ = os.RemoveAll(tmpDir) }, nil
}

func buildGalleryPollOptions(meta *galleryMeta) []dlOption {
	if meta == nil || len(meta.Items) == 0 {
		return nil
	}
	count := len(meta.Items)
	if count > maxGalleryItems {
		count = maxGalleryItems
	}

	opts := make([]dlOption, 0, count+1)
	allOpt := makeOption(
		fmt.Sprintf("📥 Download All (%d slides)", count),
		"gallery", "", "", "", 0,
	)
	allOpt.GalleryRange = fmt.Sprintf("1-%d", count)
	opts = append(opts, allOpt)

	for i := 0; i < count; i++ {
		item := meta.Items[i]
		label := fmt.Sprintf("🖼️ Slide %d · Image", i+1)
		if item.Kind == "video" {
			label = fmt.Sprintf("🎬 Slide %d · Video", i+1)
		}
		opt := makeOption(label, "gallery", "", "", "", 0)
		opt.GalleryRange = fmt.Sprintf("%d", i+1)
		opts = append(opts, opt)
	}
	return deduplicateOptions(opts)
}

func sendGalleryFile(ctx context.Context, mf *mediaFile, title, caption string, reply command.ReplyFunc) error {
	if mf.Info.HasVideo || strings.HasPrefix(strings.ToLower(mf.MimeType), "video/") {
		return sendMediaReply(ctx, mf, "video", title, caption, reply)
	}
	if mf.Size > maxInlineImageSize {
		return reply(ctx, command.Reply{
			Document: &command.DocumentReply{
				Data:     mf.Data,
				FilePath: mf.Path,
				MIMEType: mf.MimeType,
				FileName: buildImageFileName(title, mf.MimeType),
				Title:    title,
				Caption:  caption,
			},
		})
	}
	return reply(ctx, command.Reply{
		Image: &command.ImageReply{
			Data:     mf.Data,
			FilePath: mf.Path,
			MIMEType: mf.MimeType,
			Caption:  caption,
		},
	})
}

func buildImageFileName(title, mimeType string) string {
	ext := ".jpg"
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	}
	clean := sanitizeFileNameBase(title, "image")
	if strings.HasSuffix(strings.ToLower(clean), ext) {
		return clean
	}
	return clean + ext
}
