package plugins

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/shazam"
)

func withMockFreeAPITransport(t *testing.T, fn func(*http.Request) (*http.Response, error)) {
	t.Helper()
	orig := freeAPIHTTPClient
	freeAPIHTTPClient = &http.Client{Transport: recognitionTransport(fn)}
	t.Cleanup(func() { freeAPIHTTPClient = orig })
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func pngResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/png"}},
		Body:       io.NopCloser(bytes.NewReader(tinyTestPNGBytes())),
	}
}

func TestSonglinkAndShazamEnrichment(t *testing.T) {
	withMockLookup(t, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	withMockFreeAPITransport(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "open.spotify.com" && strings.HasPrefix(req.URL.Path, "/oembed"):
			return jsonResponse(200, `{"title":"Midnight City"}`), nil
		case req.URL.Host == "itunes.apple.com" && strings.HasPrefix(req.URL.Path, "/search"):
			return jsonResponse(200, `{"results":[{"trackName":"Midnight City","artistName":"M83","collectionName":"Hurry Up, We're Dreaming","trackViewUrl":"https://music.apple.com/us/album/midnight-city/123"}]}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})

	var got command.Reply
	err := songlinkCmd(t.Context(), command.Message{}, []string{"https://open.spotify.com/track/123"}, func(_ context.Context, r command.Reply) error {
		got = r
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"🎵 *Midnight City*",
		"M83",
		"*Apple Music:* https://music.apple.com/us/album/midnight-city/123",
		"*Spotify:* https://open.spotify.com/track/123",
		"*YouTube Music:* https://music.youtube.com/search?q=",
	} {
		if !strings.Contains(got.Text, want) {
			t.Fatalf("missing %q in songlink reply:\n%s", want, got.Text)
		}
	}

	links := resolveCrossPlatformLinksForMatch(t.Context(), &shazam.Match{
		Title:         "Everybody Wants To Rule The World",
		Artist:        "Tears for Fears",
		Album:         "Songs from the Big Chair",
		SongLink:      "https://www.shazam.com/track/154516901",
		AppleMusicURL: "https://music.apple.com/us/song/1802683313",
	})
	card := formatMusicLinksCard(links)
	for _, want := range []string{
		"*Apple Music:* https://music.apple.com/us/song/1802683313",
		"*Shazam:* https://www.shazam.com/track/154516901",
		"*Spotify:* https://open.spotify.com/search/",
	} {
		if !strings.Contains(card, want) {
			t.Fatalf("missing %q in enriched card:\n%s", want, card)
		}
	}
}

func TestMovieAndTVCmds(t *testing.T) {
	withMockLookup(t, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	withMockFreeAPITransport(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "v3.sg.media-imdb.com":
			return jsonResponse(200, `{"d":[{"id":"tt1375666","l":"Inception","q":"feature","qid":"movie","s":"Leonardo DiCaprio","y":2010,"i":{"imageUrl":"https://images.example.com/inception.png"}}]}`), nil
		case req.URL.Host == "api.tvmaze.com":
			return jsonResponse(200, `[{"show":{"name":"Breaking Bad","url":"https://www.tvmaze.com/shows/169/breaking-bad","status":"Ended","premiered":"2008-01-20","ended":"2019-10-11","genres":["Drama","Crime"],"rating":{"average":9.2},"network":{"name":"AMC"},"summary":"<p>High school chemistry &amp; drama.</p>","image":{"medium":"https://images.example.com/bb.png"}}}]`), nil
		case req.URL.Host == "images.example.com":
			return pngResponse(), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})

	var movieReply command.Reply
	if err := movieCmd(t.Context(), command.Message{}, []string{"inception"}, func(_ context.Context, r command.Reply) error {
		movieReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if movieReply.Image == nil || !strings.Contains(movieReply.Image.Caption, "*Inception* (2010)") || !strings.Contains(movieReply.Image.Caption, "tt1375666") {
		t.Fatalf("unexpected movie reply: %+v", movieReply)
	}

	var tvReply command.Reply
	if err := tvCmd(t.Context(), command.Message{}, []string{"breaking", "bad"}, func(_ context.Context, r command.Reply) error {
		tvReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if tvReply.Image == nil || !strings.Contains(tvReply.Image.Caption, "*Breaking Bad* (2008–2019)") || strings.Contains(tvReply.Image.Caption, "<p>") || !strings.Contains(tvReply.Image.Caption, "chemistry & drama.") {
		t.Fatalf("unexpected tv reply: %+v", tvReply)
	}
}

func TestMemegenCmdTemplateListAndRandomNSFWFilter(t *testing.T) {
	withMockLookup(t, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	var gimmeCalls atomic.Int32
	withMockFreeAPITransport(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "api.memegen.link":
			if !strings.Contains(req.URL.EscapedPath(), "/images/drake/old_way/new~q.png") {
				t.Fatalf("unexpected memegen path: %s", req.URL.EscapedPath())
			}
			return pngResponse(), nil
		case req.URL.Host == "meme-api.com":
			if gimmeCalls.Add(1) == 1 {
				return jsonResponse(200, `{"title":"NSFW","subreddit":"memes","url":"https://img.example.com/1.png","nsfw":true,"ups":10}`), nil
			}
			return jsonResponse(200, `{"title":"Clean Meme","subreddit":"golang","url":"https://img.example.com/2.png","nsfw":false,"ups":420}`), nil
		case req.URL.Host == "img.example.com":
			return pngResponse(), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})

	// List templates
	var listReply command.Reply
	if err := memegenCmd(t.Context(), command.Message{}, []string{"list"}, func(_ context.Context, r command.Reply) error {
		listReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listReply.Text, "drake") || !strings.Contains(listReply.Text, "── *Templates* ──") {
		t.Fatalf("unexpected memegen list reply: %q", listReply.Text)
	}

	// Template generation
	var tmplReply command.Reply
	if err := memegenCmd(t.Context(), command.Message{}, []string{"drake", "|", "old", "way", "|", "new?"}, func(_ context.Context, r command.Reply) error {
		tmplReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if tmplReply.Image == nil || len(tmplReply.Image.Data) == 0 {
		t.Fatalf("expected memegen PNG image, got %+v", tmplReply)
	}

	// Random meme skips NSFW and renders clean image
	var rndReply command.Reply
	if err := memegenCmd(t.Context(), command.Message{}, []string{"r/golang"}, func(_ context.Context, r command.Reply) error {
		rndReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if gimmeCalls.Load() != 2 || rndReply.Image == nil || !strings.Contains(rndReply.Image.Caption, "Clean Meme\nr/golang · ▲ 420") {
		t.Fatalf("unexpected random meme reply (calls=%d): %+v", gimmeCalls.Load(), rndReply)
	}
}

func TestShorturlAndExpandSSRFAndRedirects(t *testing.T) {
	withMockLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "127.0.0.1" || host == "localhost" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	withMockFreeAPITransport(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "is.gd":
			return &http.Response{
				StatusCode: http.StatusOK,
				Request:    req,
				Body:       io.NopCloser(strings.NewReader("https://is.gd/abc123")),
			}, nil
		case "short.example":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://hop2.example/page"}},
				Request:    req,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		case "hop2.example":
			return &http.Response{
				StatusCode: http.StatusOK,
				Request:    req,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		case "evil.example":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"http://127.0.0.1/secret"}},
				Request:    req,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})

	var shortReply command.Reply
	if err := shorturlCmd(t.Context(), command.Message{}, []string{"https://short.example/long"}, func(_ context.Context, r command.Reply) error {
		shortReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shortReply.Text, "*Short:* https://is.gd/abc123") {
		t.Fatalf("unexpected shorturl reply: %q", shortReply.Text)
	}

	var expandReply command.Reply
	if err := expandCmd(t.Context(), command.Message{}, []string{"https://short.example/abc"}, func(_ context.Context, r command.Reply) error {
		expandReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(expandReply.Text, "*Final URL:* https://hop2.example/page") || !strings.Contains(expandReply.Text, "*Redirects:* 1") {
		t.Fatalf("unexpected expand reply: %q", expandReply.Text)
	}

	var ssrfReply command.Reply
	if err := expandCmd(t.Context(), command.Message{}, []string{"https://evil.example/bounce"}, func(_ context.Context, r command.Reply) error {
		ssrfReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ssrfReply.Text, "blocked unsafe redirect target") {
		t.Fatalf("expected SSRF block on private redirect, got %q", ssrfReply.Text)
	}
}

func TestIPAndDNSCmds(t *testing.T) {
	withMockLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	origMX, origNS := lookupMXAddrs, lookupNSAddrs
	lookupMXAddrs = func(context.Context, string) ([]*net.MX, error) {
		return []*net.MX{{Host: "mail.example.com.", Pref: 10}}, nil
	}
	lookupNSAddrs = func(context.Context, string) ([]*net.NS, error) {
		return []*net.NS{{Host: "ns1.example.com."}, {Host: "ns2.example.com."}}, nil
	}
	t.Cleanup(func() { lookupMXAddrs, lookupNSAddrs = origMX, origNS })
	withMockFreeAPITransport(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "ip-api.com":
			return jsonResponse(200, `{"status":"success","country":"United States","regionName":"Virginia","city":"Ashburn","timezone":"America/New_York","isp":"Google LLC","org":"Google Public DNS","as":"AS15169 Google LLC","query":"8.8.8.8"}`), nil
		case req.URL.Host == "rdap.org":
			return jsonResponse(200, `{"ldhName":"EXAMPLE.COM","status":["client delete prohibited"],"entities":[{"roles":["registrar"],"vcardArray":["vcard",[["fn",{},"text","RESERVED-Internet Assigned Numbers Authority"]]]}],"events":[{"eventAction":"registration","eventDate":"1995-08-14T04:00:00Z"},{"eventAction":"expiration","eventDate":"2026-08-13T04:00:00Z"}]}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})

	// Reject private IPs
	var privReply command.Reply
	if err := ipCmd(t.Context(), command.Message{}, []string{"192.168.1.1"}, func(_ context.Context, r command.Reply) error {
		privReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(privReply.Text, "not allowed") {
		t.Fatalf("expected private IP rejection, got %q", privReply.Text)
	}

	// Valid IP lookup
	var ipReply command.Reply
	if err := ipCmd(t.Context(), command.Message{}, []string{"8.8.8.8"}, func(_ context.Context, r command.Reply) error {
		ipReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ipReply.Text, "*IP:* 8.8.8.8") || !strings.Contains(ipReply.Text, "Ashburn, Virginia, United States") {
		t.Fatalf("unexpected ip reply: %q", ipReply.Text)
	}

	// Valid DNS + RDAP lookup
	var dnsReply command.Reply
	if err := dnsCmd(t.Context(), command.Message{}, []string{"https://example.com/path"}, func(_ context.Context, r command.Reply) error {
		dnsReply = r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"── *Registration* ──",
		"*Domain:* example.com",
		"*Registrar:* RESERVED-Internet Assigned Numbers Authority",
		"*Registered:* 1995-08-14",
		"*A/AAAA:* 93.184.216.34",
		"*NS:* ns1.example.com, ns2.example.com",
		"*MX:* mail.example.com",
	} {
		if !strings.Contains(dnsReply.Text, want) {
			t.Fatalf("missing %q in dns reply:\n%s", want, dnsReply.Text)
		}
	}
}
