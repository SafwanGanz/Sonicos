package plugins

import (
	"encoding/base64"
	"net/url"
	"os"
	"strings"
	"sync"
)

var cookiesCache struct {
	mu       sync.Mutex
	b64Value string
	b64Path  string
}

// resolveCookiesPath returns a filesystem path to a Netscape-format cookies.txt
// file configured via COOKIES_FILE or COOKIES_B64, or "" if none is configured.
func resolveCookiesPath() string {
	if path := strings.TrimSpace(os.Getenv("COOKIES_FILE")); path != "" {
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Size() > 0 {
			return path
		}
	}

	rawB64 := strings.TrimSpace(os.Getenv("COOKIES_B64"))
	if rawB64 == "" {
		return ""
	}

	cookiesCache.mu.Lock()
	defer cookiesCache.mu.Unlock()

	if cookiesCache.b64Value == rawB64 && cookiesCache.b64Path != "" {
		if st, err := os.Stat(cookiesCache.b64Path); err == nil && !st.IsDir() && st.Size() > 0 {
			return cookiesCache.b64Path
		}
	}

	decoded, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(rawB64)
		if err != nil || len(decoded) == 0 {
			return ""
		}
	}
	if len(decoded) == 0 {
		return ""
	}

	tmp, err := os.CreateTemp("", "sonicos-cookies-*.txt")
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if _, err := tmp.Write(decoded); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}

	if cookiesCache.b64Path != "" && cookiesCache.b64Path != tmpPath {
		_ = os.Remove(cookiesCache.b64Path)
	}
	cookiesCache.b64Value = rawB64
	cookiesCache.b64Path = tmpPath
	return tmpPath
}

func cookieArgs() []string {
	if p := resolveCookiesPath(); p != "" {
		return []string{"--cookies", p}
	}
	return nil
}

func hasCookiesConfigured() bool {
	return resolveCookiesPath() != ""
}

func isTikTokHost(host string) bool {
	host = strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(host, "www."), "m."))
	return host == "tiktok.com" || host == "vm.tiktok.com" || host == "vt.tiktok.com"
}

// resolveProxyURL returns a validated proxy URL from TIKTOK_PROXY (for TikTok
// URLs) or MEDIA_PROXY, or "" if none is configured or valid.
func resolveProxyURL(mediaURL string) string {
	raw := ""
	if parsed, err := url.Parse(strings.TrimSpace(mediaURL)); err == nil && isTikTokHost(parsed.Hostname()) {
		raw = strings.TrimSpace(os.Getenv("TIKTOK_PROXY"))
	}
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("MEDIA_PROXY"))
	}
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5":
		u.Scheme = "socks5h"
		return u.String()
	case "http", "https", "socks5h", "socks4":
		return u.String()
	default:
		return ""
	}
}

func proxyArgs(mediaURL string) []string {
	if p := resolveProxyURL(mediaURL); p != "" {
		return []string{"--proxy", p}
	}
	return nil
}

// networkArgs forces IPv4 for yt-dlp and gallery-dl by default so downloads
// don't fail with ENETUNREACH on hosts without a global IPv6 route.
// Set MEDIA_FORCE_IPV4=false to allow IPv6.
func networkArgs() []string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MEDIA_FORCE_IPV4"))) {
	case "0", "false", "no", "off":
		return nil
	default:
		return []string{"--force-ipv4"}
	}
}
