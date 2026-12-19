package shazam

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

var discoveryBaseURL = "https://amp.shazam.com"

const defaultUserAgent = "Dalvik/2.1.0 (Linux; U; Android 5.0.2; VS980 4G Build/LRX22G)"

// Match represents a recognized track returned by Shazam.
type Match struct {
	Title         string
	Artist        string
	SongLink      string
	AppleMusicURL string
	Album         string
}

type recognizePayload struct {
	Timezone    string           `json:"timezone"`
	Signature   recognizeSigBody `json:"signature"`
	Timestamp   int64            `json:"timestamp"`
	Context     struct{}         `json:"context"`
	Geolocation struct{}         `json:"geolocation"`
}

type recognizeSigBody struct {
	URI      string `json:"uri"`
	SampleMS int    `json:"samplems"`
}

type shazamTrack struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	URL      string `json:"url"`
	Share    *struct {
		Href string `json:"href"`
	} `json:"share"`
	Hub *struct {
		Actions []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			URI  string `json:"uri"`
		} `json:"actions"`
	} `json:"hub"`
	Sections []struct {
		Type     string `json:"type"`
		Metadata []struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"metadata"`
	} `json:"sections"`
}

type discoveryResponse struct {
	Matches []json.RawMessage `json:"matches"`
	Track   *shazamTrack      `json:"track"`
}

// NewHTTPClient returns an HTTP client configured with an IPv4-first transport
// (honoring MEDIA_FORCE_IPV4=false to allow dual-stack) for querying Shazam.
func NewHTTPClient() *http.Client {
	network := "tcp4"
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MEDIA_FORCE_IPV4"))) {
	case "false", "0", "no", "off":
		network = "tcp"
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		MaxIdleConns:        16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
	}
}

// RecognizePCM16LE fingerprints 16 kHz mono s16le PCM audio (trying the middle
// 12 seconds first, and falling back to the opening 12 seconds on longer clips)
// and queries Shazam without requiring an API key.
func RecognizePCM16LE(ctx context.Context, client *http.Client, pcm []byte) (*Match, error) {
	if len(pcm) < hopLen*2*refLag {
		return nil, fmt.Errorf("audio clip too short for recognition (%d bytes)", len(pcm))
	}
	samples := DecodePCM16LE(pcm)
	mid := MiddleSegment(samples, SegmentSeconds)

	sig, err := FingerprintSamples(mid)
	if err != nil {
		return nil, err
	}
	match, err := RecognizeSignature(ctx, client, sig)
	if err != nil || match != nil {
		return match, err
	}

	maxSamples := SegmentSeconds * SampleRate
	if len(samples) > maxSamples {
		startSig, startErr := FingerprintSamples(samples[:maxSamples])
		if startErr == nil {
			return RecognizeSignature(ctx, client, startSig)
		}
	}
	return nil, nil
}

// RecognizeSignature sends an encoded Shazam Signature to the discovery/v5 endpoint.
func RecognizeSignature(ctx context.Context, client *http.Client, sig Signature) (*Match, error) {
	if client == nil {
		client = http.DefaultClient
	}
	base := strings.TrimRight(discoveryBaseURL, "/")
	u1 := strings.ToUpper(uuid.NewString())
	u2 := strings.ToUpper(uuid.NewString())
	endpoint := fmt.Sprintf(
		"%s/discovery/v5/en-US/US/iphone/-/tag/%s/%s?sync=true&webv3=true&sampling=true&connected=&shazamapiversion=v3&sharehub=true&hubv5minorversion=v5.1&hidelb=true&video=v3",
		base, u1, u2,
	)

	payload := recognizePayload{
		Timezone: "UTC",
		Signature: recognizeSigBody{
			URI:      sig.URI,
			SampleMS: sig.SampleMS,
		},
		Timestamp: time.Now().UnixMilli(),
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("X-Shazam-Platform", "IPHONE")
	req.Header.Set("X-Shazam-AppVersion", "14.1.0")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("shazam HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
	}

	var parsed discoveryResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode shazam response: %w", err)
	}
	if len(parsed.Matches) == 0 || parsed.Track == nil || strings.TrimSpace(parsed.Track.Title) == "" {
		return nil, nil
	}
	return matchFromTrack(parsed.Track), nil
}

// LookupTrack fetches metadata for a known Shazam track ID without audio.
func LookupTrack(ctx context.Context, client *http.Client, trackID string) (*Match, error) {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return nil, fmt.Errorf("missing Shazam track ID")
	}
	if client == nil {
		client = http.DefaultClient
	}
	base := strings.TrimRight(discoveryBaseURL, "/")
	endpoint := fmt.Sprintf("%s/discovery/v5/en-US/US/iphone/-/track/%s?shazamapiversion=v3&video=v3", base, trackID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("X-Shazam-Platform", "IPHONE")
	req.Header.Set("X-Shazam-AppVersion", "14.1.0")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("shazam track lookup HTTP %d", resp.StatusCode)
	}
	var track shazamTrack
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&track); err != nil {
		return nil, err
	}
	if strings.TrimSpace(track.Title) == "" {
		return nil, nil
	}
	return matchFromTrack(&track), nil
}

func matchFromTrack(track *shazamTrack) *Match {
	if track == nil {
		return nil
	}
	songLink := ""
	if track.Share != nil && strings.TrimSpace(track.Share.Href) != "" {
		songLink = strings.TrimSpace(track.Share.Href)
	} else {
		songLink = strings.TrimSpace(track.URL)
	}

	var appleMusicURL string
	if track.Hub != nil {
		for _, act := range track.Hub.Actions {
			if act.Type == "applemusicplay" && strings.TrimSpace(act.ID) != "" {
				appleMusicURL = "https://music.apple.com/us/song/" + strings.TrimSpace(act.ID)
				break
			}
		}
	}

	var album string
	for _, sec := range track.Sections {
		if sec.Type == "SONG" {
			for _, meta := range sec.Metadata {
				if strings.EqualFold(meta.Title, "Album") {
					album = strings.TrimSpace(meta.Text)
					break
				}
			}
		}
	}

	return &Match{
		Title:         strings.TrimSpace(track.Title),
		Artist:        strings.TrimSpace(track.Subtitle),
		SongLink:      songLink,
		AppleMusicURL: appleMusicURL,
		Album:         album,
	}
}
