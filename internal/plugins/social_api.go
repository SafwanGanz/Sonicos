package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var socialAPIClient = &http.Client{Timeout: 9 * time.Minute}

func isInstagramMediaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	return host == "instagram.com" || strings.HasSuffix(host, ".instagram.com") || host == "instagr.am"
}

func socialAPIConfigured() bool {
	return strings.TrimSpace(os.Getenv("SOCIAL_DL_API_URL")) != ""
}

// downloadFromSocialAPI receives a media file from the standalone social-dl service.
func downloadFromSocialAPI(ctx context.Context, mediaURL, format string) (*mediaFile, error) {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("SOCIAL_DL_API_URL")), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		return nil, fmt.Errorf("SOCIAL_DL_API_URL must be an https URL (localhost is allowed for development)")
	}
	apiKey := strings.TrimSpace(os.Getenv("SOCIAL_DL_API_KEY"))
	if apiKey == "" {
		return nil, fmt.Errorf("SOCIAL_DL_API_KEY is not configured")
	}
	body, _ := json.Marshal(struct {
		URL    string `json:"url"`
		Format string `json:"format"`
	}{URL: mediaURL, Format: format})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/download", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := socialAPIClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("social-dl API request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("social-dl API returned %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	if resp.ContentLength > maxFileSize {
		return nil, fmt.Errorf("download exceeds the 2 GB limit")
	}
	tmpDir, err := os.MkdirTemp("", "sonicos-social-api-*")
	if err != nil {
		return nil, err
	}
	ext := ".mp4"
	mimeType := "video/mp4"
	if format == "audio" {
		ext, mimeType = ".mp3", "audio/mpeg"
	}
	path := filepath.Join(tmpDir, "media"+ext)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxFileSize+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n == 0 || n > maxFileSize {
		_ = os.RemoveAll(tmpDir)
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return nil, fmt.Errorf("download response is empty or exceeds the 2 GB limit")
	}
	mf, err := finalizeMedia(ctx, path, mimeType)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	mf.cleanup = func() { _ = os.RemoveAll(tmpDir) }
	return mf, nil
}
