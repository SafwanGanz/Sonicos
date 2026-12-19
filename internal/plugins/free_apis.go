package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/shazam"
)

var (
	itunesBaseURL        = "https://itunes.apple.com"
	spotifyOEmbedBaseURL = "https://open.spotify.com"
	youtubeOEmbedBaseURL = "https://www.youtube.com"
	imdbSuggestBaseURL   = "https://v3.sg.media-imdb.com"
	tvmazeBaseURL        = "https://api.tvmaze.com"
	memeAPIBaseURL       = "https://meme-api.com"
	memegenBaseURL       = "https://api.memegen.link"
	isgdBaseURL          = "https://is.gd"
	ipAPIBaseURL         = "http://ip-api.com"
	rdapBaseURL          = "https://rdap.org"

	freeAPIHTTPClient = shazam.NewHTTPClient()
	lookupMXAddrs     = func(ctx context.Context, name string) ([]*net.MX, error) {
		return net.DefaultResolver.LookupMX(ctx, name)
	}
	lookupNSAddrs = func(ctx context.Context, name string) ([]*net.NS, error) {
		return net.DefaultResolver.LookupNS(ctx, name)
	}

	htmlTagRe     = regexp.MustCompile(`<[^>]*>`)
	subredditRe   = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)
	shazamTrackRe = regexp.MustCompile(`/track/(\d+)`)
	appleTrackRe  = regexp.MustCompile(`/(\d+)(?:[/?]|$)`)
)

func init() {
	for _, cmd := range []command.Command{
		{
			Name:         "songlink",
			Aliases:      []string{"odesli", "musiclink"},
			Category:     "Media",
			ReplySection: "MUSIC LINKS",
			Description:  "Get cross-platform music links (Apple Music, Spotify, YouTube Music) from a song URL or name",
			Handler:      songlinkCmd,
		},
		{
			Name:         "movie",
			Aliases:      []string{"film", "imdb"},
			Category:     "Utilities",
			ReplySection: "MOVIE",
			Description:  "Search movies via IMDb: !movie <title>",
			Handler:      movieCmd,
		},
		{
			Name:         "tv",
			Aliases:      []string{"show", "series"},
			Category:     "Utilities",
			ReplySection: "TV SHOW",
			Description:  "Search TV series via TVMaze: !tv <title>",
			Handler:      tvCmd,
		},
		{
			Name:         "memegen",
			Aliases:      []string{"rmeme", "dankmeme"},
			Category:     "Media & Stickers",
			ReplySection: "MEME",
			Description:  "Fetch random memes or generate template memes: !memegen [subreddit | list | template | top | bottom]",
			Handler:      memegenCmd,
		},
		{
			Name:         "shorturl",
			Aliases:      []string{"shorten"},
			Category:     "Utilities",
			ReplySection: "LINK TOOLS",
			Description:  "Shorten a URL via is.gd: !shorturl <url>",
			Handler:      shorturlCmd,
		},
		{
			Name:         "expand",
			Aliases:      []string{"unshorten"},
			Category:     "Utilities",
			ReplySection: "LINK TOOLS",
			Description:  "Safely reveal the final destination of a shortened URL: !expand <url>",
			Handler:      expandCmd,
		},
		{
			Name:         "ip",
			Aliases:      []string{"ipinfo"},
			Category:     "Utilities",
			ReplySection: "NETWORK",
			Description:  "Look up IP geolocation, ISP, and ASN: !ip <ip_or_domain>",
			Handler:      ipCmd,
		},
		{
			Name:         "dns",
			Aliases:      []string{"whois", "rdap"},
			Category:     "Utilities",
			ReplySection: "NETWORK",
			Description:  "Inspect DNS records and RDAP registration info for a domain: !dns <domain>",
			Handler:      dnsCmd,
		},
	} {
		command.Register(cmd)
	}
}

func freeAPIGet(ctx context.Context, rawURL string, limit int64, acceptMIMEPrefix string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", "SonicosBot/1.0 (+https://github.com/SafwanGanz/Sonicos)")
	resp, err := freeAPIHTTPClient.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()

	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if acceptMIMEPrefix != "" && resp.StatusCode == http.StatusOK && !strings.HasPrefix(ct, acceptMIMEPrefix) {
		return nil, ct, resp.StatusCode, fmt.Errorf("unexpected content type %q", ct)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return body, ct, resp.StatusCode, err
}

func freeAPIGetJSON(ctx context.Context, rawURL string, out any) error {
	body, _, status, err := freeAPIGet(ctx, rawURL, 4<<20, "")
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("HTTP %d", status)
	}
	return json.Unmarshal(body, out)
}

func extractURLArg(args []string, msg command.Message) string {
	if len(args) > 0 {
		for _, tok := range args {
			if m := urlInText.FindString(tok); m != "" {
				return m
			}
		}
		return strings.TrimSpace(args[0])
	}
	if m := urlInText.FindString(msg.QuotedText); m != "" {
		return m
	}
	return ""
}

func fetchPosterBytes(ctx context.Context, posterURL string, maxBytes int64) ([]byte, string, bool) {
	safeURL, err := validateMediaURL(ctx, posterURL)
	if err != nil {
		return nil, "", false
	}
	data, ct, status, err := freeAPIGet(ctx, safeURL, maxBytes, "image/")
	if err != nil || status != http.StatusOK || len(data) == 0 {
		return nil, "", false
	}
	return data, ct, true
}

// ---------- #1 Cross-platform Music Links (songlink + shazam enrichment) ----------

type musicLinks struct {
	Title         string
	Artist        string
	Album         string
	AppleMusicURL string
	SpotifyURL    string
	YouTubeURL    string
	ShazamURL     string
}

type itunesTrack struct {
	TrackName      string `json:"trackName"`
	ArtistName     string `json:"artistName"`
	CollectionName string `json:"collectionName"`
	TrackViewURL   string `json:"trackViewUrl"`
}

func searchItunesSong(ctx context.Context, term string) (*itunesTrack, error) {
	u := strings.TrimRight(itunesBaseURL, "/") + "/search?term=" + url.QueryEscape(term) + "&entity=song&country=US&limit=1"
	var res struct {
		Results []itunesTrack `json:"results"`
	}
	if err := freeAPIGetJSON(ctx, u, &res); err != nil {
		return nil, err
	}
	if len(res.Results) == 0 {
		return nil, nil
	}
	return &res.Results[0], nil
}

func lookupItunesByID(ctx context.Context, trackID string) (*itunesTrack, error) {
	u := strings.TrimRight(itunesBaseURL, "/") + "/lookup?id=" + url.QueryEscape(trackID) + "&country=US"
	var res struct {
		Results []itunesTrack `json:"results"`
	}
	if err := freeAPIGetJSON(ctx, u, &res); err != nil {
		return nil, err
	}
	for _, item := range res.Results {
		if strings.TrimSpace(item.TrackName) != "" {
			return &item, nil
		}
	}
	return nil, nil
}

func resolveCrossPlatformLinksForMatch(ctx context.Context, match *shazam.Match) musicLinks {
	links := musicLinks{
		Title:         match.Title,
		Artist:        match.Artist,
		Album:         match.Album,
		AppleMusicURL: match.AppleMusicURL,
		ShazamURL:     match.SongLink,
	}
	if links.AppleMusicURL == "" {
		query := strings.TrimSpace(match.Title + " " + match.Artist)
		if track, err := searchItunesSong(ctx, query); err == nil && track != nil && track.TrackViewURL != "" {
			links.AppleMusicURL = track.TrackViewURL
			if links.Album == "" {
				links.Album = track.CollectionName
			}
		}
	}
	fillDefaultSearchLinks(&links)
	return links
}

func fillDefaultSearchLinks(links *musicLinks) {
	q := strings.TrimSpace(links.Title + " " + links.Artist)
	if q == "" {
		return
	}
	if links.SpotifyURL == "" {
		links.SpotifyURL = "https://open.spotify.com/search/" + url.PathEscape(q)
	}
	if links.YouTubeURL == "" {
		links.YouTubeURL = "https://music.youtube.com/search?q=" + url.QueryEscape(q)
	}
}

func formatMusicLinksCard(links musicLinks) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🎵 *%s*", strings.TrimSpace(links.Title))
	if strings.TrimSpace(links.Artist) != "" {
		b.WriteByte('\n')
		b.WriteString(strings.TrimSpace(links.Artist))
	}
	if strings.TrimSpace(links.Album) != "" {
		fmt.Fprintf(&b, "\n_Album:_ %s", strings.TrimSpace(links.Album))
	}
	var rows []string
	if links.AppleMusicURL != "" {
		rows = append(rows, "*Apple Music:* "+links.AppleMusicURL)
	}
	if links.SpotifyURL != "" {
		rows = append(rows, "*Spotify:* "+links.SpotifyURL)
	}
	if links.YouTubeURL != "" {
		rows = append(rows, "*YouTube Music:* "+links.YouTubeURL)
	}
	if links.ShazamURL != "" {
		rows = append(rows, "*Shazam:* "+links.ShazamURL)
	}
	if len(rows) > 0 {
		b.WriteString("\n\n")
		b.WriteString(commandSection("Listen", rows...))
	}
	return strings.TrimSpace(b.String())
}

func songlinkCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	input := strings.TrimSpace(strings.Join(args, " "))
	if input == "" {
		input = strings.TrimSpace(msg.QuotedText)
	}
	if input == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage",
			guideRow(p, "songlink <url or song name>", "Find Apple Music, Spotify & YouTube Music links"),
		)})
	}

	return withProgress(ctx, msg, reply, "MUSIC LINKS", "Resolving track links…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		var links musicLinks
		query := input

		if rawURL := urlInText.FindString(input); rawURL != "" {
			safeURL, err := validateMediaURL(ctx, rawURL)
			if err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
			}
			u, _ := url.Parse(safeURL)
			host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m."))

			switch {
			case host == "open.spotify.com":
				links.SpotifyURL = safeURL
				var oe struct {
					Title string `json:"title"`
				}
				oembedURL := strings.TrimRight(spotifyOEmbedBaseURL, "/") + "/oembed?url=" + url.QueryEscape(safeURL)
				if err := freeAPIGetJSON(ctx, oembedURL, &oe); err == nil && strings.TrimSpace(oe.Title) != "" {
					query = strings.TrimSpace(oe.Title)
					links.Title = query
				}
			case host == "youtube.com" || host == "youtu.be" || host == "music.youtube.com":
				links.YouTubeURL = safeURL
				var oe struct {
					Title      string `json:"title"`
					AuthorName string `json:"author_name"`
				}
				oembedURL := strings.TrimRight(youtubeOEmbedBaseURL, "/") + "/oembed?url=" + url.QueryEscape(safeURL) + "&format=json"
				if err := freeAPIGetJSON(ctx, oembedURL, &oe); err == nil && strings.TrimSpace(oe.Title) != "" {
					query = strings.TrimSpace(oe.Title)
					links.Title = query
					if !strings.Contains(strings.ToLower(query), strings.ToLower(strings.TrimSpace(oe.AuthorName))) {
						links.Artist = strings.TrimSpace(oe.AuthorName)
					}
				}
			case host == "music.apple.com":
				links.AppleMusicURL = safeURL
				trackID := strings.TrimSpace(u.Query().Get("i"))
				if trackID == "" {
					if m := appleTrackRe.FindStringSubmatch(u.Path); len(m) == 2 {
						trackID = m[1]
					}
				}
				if trackID != "" {
					if tr, err := lookupItunesByID(ctx, trackID); err == nil && tr != nil {
						links.Title = tr.TrackName
						links.Artist = tr.ArtistName
						links.Album = tr.CollectionName
						if tr.TrackViewURL != "" {
							links.AppleMusicURL = tr.TrackViewURL
						}
						query = strings.TrimSpace(tr.TrackName + " " + tr.ArtistName)
					}
				}
			case host == "shazam.com":
				links.ShazamURL = safeURL
				if m := shazamTrackRe.FindStringSubmatch(u.Path); len(m) == 2 {
					if sm, err := shazam.LookupTrack(ctx, freeAPIHTTPClient, m[1]); err == nil && sm != nil {
						links.Title = sm.Title
						links.Artist = sm.Artist
						links.Album = sm.Album
						links.AppleMusicURL = sm.AppleMusicURL
						if sm.SongLink != "" {
							links.ShazamURL = sm.SongLink
						}
						query = strings.TrimSpace(sm.Title + " " + sm.Artist)
					}
				}
			}
		}

		if links.AppleMusicURL == "" || links.Title == "" {
			tr, err := searchItunesSong(ctx, query)
			if err != nil && links.Title == "" {
				return reply(ctx, command.Reply{Text: "Couldn't look up that song right now."})
			}
			if tr != nil {
				if links.Title == "" {
					links.Title = tr.TrackName
				}
				if links.Artist == "" {
					links.Artist = tr.ArtistName
				}
				if links.Album == "" {
					links.Album = tr.CollectionName
				}
				if links.AppleMusicURL == "" {
					links.AppleMusicURL = tr.TrackViewURL
				}
			}
		}

		if strings.TrimSpace(links.Title) == "" {
			return reply(ctx, command.Reply{Text: "No matching song found. Try including the artist name."})
		}

		fillDefaultSearchLinks(&links)
		return reply(ctx, command.Reply{Text: formatMusicLinksCard(links)})
	})
}

// ---------- #3 Movie & TV Lookup ----------

type imdbEntry struct {
	ID    string `json:"id"`
	Title string `json:"l"`
	Type  string `json:"q"`
	QID   string `json:"qid"`
	Stars string `json:"s"`
	Year  int    `json:"y"`
	Image *struct {
		URL string `json:"imageUrl"`
	} `json:"i"`
}

func imdbSuggestionBucket(query string) string {
	for _, r := range strings.ToLower(strings.TrimSpace(query)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return string(r)
		}
		break
	}
	return "x"
}

func movieCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "movie <title>", "Search movies on IMDb"))})
	}

	return withProgress(ctx, msg, reply, "MOVIE", "Searching IMDb…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		bucket := imdbSuggestionBucket(query)
		endpoint := fmt.Sprintf("%s/suggestion/%s/%s.json", strings.TrimRight(imdbSuggestBaseURL, "/"), bucket, url.PathEscape(strings.ToLower(query)))
		var res struct {
			D []imdbEntry `json:"d"`
		}
		if err := freeAPIGetJSON(ctx, endpoint, &res); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't reach IMDb right now."})
		}

		var picked *imdbEntry
		for i := range res.D {
			it := &res.D[i]
			if !strings.HasPrefix(it.ID, "tt") {
				continue
			}
			if it.QID == "movie" || it.QID == "tvMovie" || it.QID == "feature" {
				picked = it
				break
			}
			if picked == nil {
				picked = it
			}
		}
		if picked == nil {
			return reply(ctx, command.Reply{Text: "No matching movie found on IMDb."})
		}

		var b strings.Builder
		fmt.Fprintf(&b, "🎬 *%s*", picked.Title)
		if picked.Year > 0 {
			fmt.Fprintf(&b, " (%d)", picked.Year)
		}
		if picked.Type != "" {
			fmt.Fprintf(&b, "\n*Type:* %s", picked.Type)
		}
		if picked.Stars != "" {
			fmt.Fprintf(&b, "\n*Cast:* %s", picked.Stars)
		}
		fmt.Fprintf(&b, "\n*IMDb:* https://www.imdb.com/title/%s/", picked.ID)

		caption := b.String()
		if picked.Image != nil && picked.Image.URL != "" {
			if img, mime, ok := fetchPosterBytes(ctx, picked.Image.URL, 5<<20); ok {
				return reply(ctx, command.Reply{Image: &command.ImageReply{Data: img, MIMEType: mime, Caption: caption}})
			}
		}
		return reply(ctx, command.Reply{Text: caption})
	})
}

func stripHTMLText(raw string) string {
	plain := htmlTagRe.ReplaceAllString(raw, "")
	return strings.TrimSpace(html.UnescapeString(plain))
}

func tvCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "tv <title>", "Search TV series on TVMaze"))})
	}

	return withProgress(ctx, msg, reply, "TV SHOW", "Searching TVMaze…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		endpoint := fmt.Sprintf("%s/search/shows?q=%s", strings.TrimRight(tvmazeBaseURL, "/"), url.QueryEscape(query))
		var results []struct {
			Show struct {
				Name      string   `json:"name"`
				URL       string   `json:"url"`
				Status    string   `json:"status"`
				Premiered string   `json:"premiered"`
				Ended     string   `json:"ended"`
				Genres    []string `json:"genres"`
				Summary   string   `json:"summary"`
				Rating    struct {
					Average *float64 `json:"average"`
				} `json:"rating"`
				Network *struct {
					Name string `json:"name"`
				} `json:"network"`
				WebChannel *struct {
					Name string `json:"name"`
				} `json:"webChannel"`
				Image *struct {
					Medium   string `json:"medium"`
					Original string `json:"original"`
				} `json:"image"`
			} `json:"show"`
		}
		if err := freeAPIGetJSON(ctx, endpoint, &results); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't reach TVMaze right now."})
		}
		if len(results) == 0 {
			return reply(ctx, command.Reply{Text: "No matching TV show found."})
		}

		sh := results[0].Show
		var b strings.Builder
		fmt.Fprintf(&b, "📺 *%s*", sh.Name)
		if len(sh.Premiered) >= 4 {
			endYear := "Present"
			if len(sh.Ended) >= 4 {
				endYear = sh.Ended[:4]
			}
			fmt.Fprintf(&b, " (%s–%s)", sh.Premiered[:4], endYear)
		}
		if sh.Rating.Average != nil {
			fmt.Fprintf(&b, "\n*Rating:* %.1f/10", *sh.Rating.Average)
		}
		if sh.Status != "" {
			fmt.Fprintf(&b, "\n*Status:* %s", sh.Status)
		}
		if len(sh.Genres) > 0 {
			fmt.Fprintf(&b, "\n*Genres:* %s", strings.Join(sh.Genres, ", "))
		}
		netName := ""
		if sh.Network != nil && sh.Network.Name != "" {
			netName = sh.Network.Name
		} else if sh.WebChannel != nil && sh.WebChannel.Name != "" {
			netName = sh.WebChannel.Name
		}
		if netName != "" {
			fmt.Fprintf(&b, "\n*Network:* %s", netName)
		}
		if summary := stripHTMLText(sh.Summary); summary != "" {
			fmt.Fprintf(&b, "\n\n%s", truncateRunes(summary, 280))
		}
		if sh.URL != "" {
			fmt.Fprintf(&b, "\n*Link:* %s", sh.URL)
		}

		caption := b.String()
		if sh.Image != nil {
			posterURL := sh.Image.Medium
			if posterURL == "" {
				posterURL = sh.Image.Original
			}
			if posterURL != "" {
				if img, mime, ok := fetchPosterBytes(ctx, posterURL, 5<<20); ok {
					return reply(ctx, command.Reply{Image: &command.ImageReply{Data: img, MIMEType: mime, Caption: caption}})
				}
			}
		}
		return reply(ctx, command.Reply{Text: caption})
	})
}

// ---------- #4 Meme Fetcher & Template Generator ----------

var popularMemeTemplates = []string{
	"drake", "distracted", "buzz", "gru", "doge",
	"fry", "pigeon", "woman-cat", "cmm", "two-buttons",
	"stonks", "disastergirl", "fine", "expanding-brain", "astronaut",
}

func encodeMemegenText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "_"
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '_':
			b.WriteString("__")
		case '-':
			b.WriteString("--")
		case ' ':
			b.WriteByte('_')
		case '?':
			b.WriteString("~q")
		case '&':
			b.WriteString("~a")
		case '%':
			b.WriteString("~p")
		case '#':
			b.WriteString("~h")
		case '/':
			b.WriteString("~s")
		case '"':
			b.WriteString("''")
		case '\n':
			b.WriteString("~n")
		default:
			b.WriteRune(r)
		}
	}
	return url.PathEscape(b.String())
}

func sanitizeMemegenTemplate(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func memegenCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	joined := strings.TrimSpace(strings.Join(args, " "))
	low := strings.ToLower(joined)

	if low == "list" || low == "templates" || low == "help" {
		return reply(ctx, command.Reply{
			Text: commandSection("Templates",
				strings.Join(popularMemeTemplates, ", "),
			) + "\n\n" + commandSection("Usage",
				guideRow(p, "memegen drake | old way | new way", "Generate a template meme"),
				guideRow(p, "memegen [subreddit]", "Fetch a random clean meme"),
			),
		})
	}

	if strings.Contains(joined, "|") {
		parts := strings.Split(joined, "|")
		tmpl := sanitizeMemegenTemplate(parts[0])
		if tmpl == "" {
			return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(p, "memegen drake | old way | new way", "Provide a template name"))})
		}
		top := encodeMemegenText(parts[1])
		bottom := "_"
		if len(parts) > 2 {
			bottom = encodeMemegenText(strings.Join(parts[2:], " "))
		}
		return withProgress(ctx, msg, reply, "MEME", "Generating meme…", "", func(ctx context.Context, reply command.ReplyFunc) error {
			imgURL := fmt.Sprintf("%s/images/%s/%s/%s.png", strings.TrimRight(memegenBaseURL, "/"), tmpl, top, bottom)
			data, mime, status, err := freeAPIGet(ctx, imgURL, 8<<20, "image/")
			if err != nil || status != http.StatusOK || len(data) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't generate meme for template %q. Use %smemegen list to see templates.", tmpl, p)})
			}
			return reply(ctx, command.Reply{Image: &command.ImageReply{Data: data, MIMEType: mime}})
		})
	}

	subreddit := ""
	if len(args) > 0 {
		cand := strings.TrimPrefix(strings.TrimSpace(args[0]), "r/")
		if !subredditRe.MatchString(cand) {
			return reply(ctx, command.Reply{Text: "Invalid subreddit name."})
		}
		subreddit = cand
	}

	return withProgress(ctx, msg, reply, "MEME", "Fetching meme…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		endpoint := strings.TrimRight(memeAPIBaseURL, "/") + "/gimme"
		if subreddit != "" {
			endpoint += "/" + url.PathEscape(subreddit)
		}

		type memeResp struct {
			Title     string `json:"title"`
			Subreddit string `json:"subreddit"`
			URL       string `json:"url"`
			NSFW      bool   `json:"nsfw"`
			Ups       int    `json:"ups"`
			Message   string `json:"message"`
		}

		var chosen *memeResp
		for range 3 {
			var res memeResp
			if err := freeAPIGetJSON(ctx, endpoint, &res); err != nil {
				return reply(ctx, command.Reply{Text: "Couldn't fetch a meme right now."})
			}
			if res.URL == "" {
				if res.Message != "" {
					return reply(ctx, command.Reply{Text: res.Message})
				}
				return reply(ctx, command.Reply{Text: "No meme returned for that subreddit."})
			}
			if res.NSFW {
				continue
			}
			chosen = &res
			break
		}
		if chosen == nil {
			return reply(ctx, command.Reply{Text: "Only NSFW posts were returned; skipped for safety."})
		}

		safeURL, err := validateMediaURL(ctx, chosen.URL)
		if err != nil {
			return reply(ctx, command.Reply{Text: "Meme URL was blocked for safety."})
		}
		data, mime, status, err := freeAPIGet(ctx, safeURL, 8<<20, "image/")
		if err != nil || status != http.StatusOK || len(data) == 0 {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("%s\n%s", chosen.Title, chosen.URL)})
		}
		caption := fmt.Sprintf("%s\nr/%s · ▲ %d", chosen.Title, chosen.Subreddit, chosen.Ups)
		return reply(ctx, command.Reply{Image: &command.ImageReply{Data: data, MIMEType: mime, Caption: caption}})
	})
}

// ---------- #7 Link Shortener & Unshortener ----------

func shorturlCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	rawURL := extractURLArg(args, msg)
	if rawURL == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "shorturl <url>", "Shorten a URL via is.gd"))})
	}
	return withProgress(ctx, msg, reply, "LINK TOOLS", "Shortening URL…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		safeURL, err := validateMediaURL(ctx, rawURL)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
		}
		endpoint := strings.TrimRight(isgdBaseURL, "/") + "/create.php?format=simple&url=" + url.QueryEscape(safeURL)
		body, _, status, err := freeAPIGet(ctx, endpoint, 4096, "")
		if err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't reach the URL shortener right now."})
		}
		short := strings.TrimSpace(string(body))
		if status != http.StatusOK || (!strings.HasPrefix(short, "https://") && !strings.HasPrefix(short, "http://")) {
			if short == "" {
				short = fmt.Sprintf("HTTP %d", status)
			}
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't shorten URL: %s", short)})
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("*Short:* %s\n*Original:* %s", short, safeURL)})
	})
}

func expandCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	rawURL := extractURLArg(args, msg)
	if rawURL == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "expand <url>", "Trace shortened URL redirects safely"))})
	}
	return withProgress(ctx, msg, reply, "LINK TOOLS", "Tracing redirects…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		safeURL, err := validateMediaURL(ctx, rawURL)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
		}

		var hops []string
		var redirectErr error
		client := *freeAPIHTTPClient
		client.Timeout = 12 * time.Second
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			if _, verr := validateMediaURL(req.Context(), req.URL.String()); verr != nil {
				redirectErr = fmt.Errorf("blocked unsafe redirect target: %w", verr)
				return redirectErr
			}
			hops = append(hops, req.URL.String())
			return nil
		}

		traceMethod := func(method string) (*http.Response, error) {
			req, rerr := http.NewRequestWithContext(ctx, method, safeURL, nil)
			if rerr != nil {
				return nil, rerr
			}
			req.Header.Set("User-Agent", "SonicosBot/1.0 (+https://github.com/SafwanGanz/Sonicos)")
			return client.Do(req)
		}

		resp, err := traceMethod(http.MethodHead)
		if resp != nil {
			resp.Body.Close()
		}
		if redirectErr == nil && (err != nil || (resp != nil && (resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotImplemented))) {
			hops = nil
			resp, err = traceMethod(http.MethodGet)
			if resp != nil {
				resp.Body.Close()
			}
		}
		if redirectErr != nil {
			return reply(ctx, command.Reply{Text: redirectErr.Error()})
		}
		if err != nil && resp == nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't expand URL: %v", err)})
		}

		finalURL := safeURL
		if resp != nil && resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		if _, verr := validateMediaURL(ctx, finalURL); verr != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Blocked unsafe destination: %v", verr)})
		}

		var b strings.Builder
		fmt.Fprintf(&b, "*Final URL:* %s\n*Redirects:* %d", finalURL, len(hops))
		if len(hops) > 1 && len(hops) <= 5 {
			fmt.Fprintf(&b, "\n*Chain:* %s", strings.Join(hops, " -> "))
		}
		return reply(ctx, command.Reply{Text: b.String()})
	})
}

// ---------- #9 IP & Domain/DNS/RDAP Lookup ----------

func normalizeHostTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		}
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		s = host
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}

func ipCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "ip <ip_or_domain>", "Look up IP geolocation, ISP & ASN"))})
	}
	target := normalizeHostTarget(args[0])
	if target == "" {
		return reply(ctx, command.Reply{Text: "Provide a valid IP address or domain."})
	}

	return withProgress(ctx, msg, reply, "NETWORK", "Looking up IP…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		var ipAddr netip.Addr
		if parsed, err := netip.ParseAddr(target); err == nil {
			ipAddr = parsed.Unmap()
			if !isPublicAddr(ipAddr) {
				return reply(ctx, command.Reply{Text: "Private, loopback, and reserved IP addresses are not allowed."})
			}
		} else {
			if isBlockedHostname(target) {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Host %q is not allowed.", target)})
			}
			lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			addrs, err := lookupIPAddrs(lookupCtx, target)
			if err != nil || len(addrs) == 0 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Could not resolve host %q.", target)})
			}
			var foundPublic bool
			for _, a := range addrs {
				if isPublicAddr(a) {
					ipAddr = a.Unmap()
					foundPublic = true
					break
				}
			}
			if !foundPublic {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Host %q resolves to a non-public IP address.", target)})
			}
		}

		endpoint := fmt.Sprintf("%s/json/%s?fields=status,message,country,regionName,city,timezone,isp,org,as,reverse,query", strings.TrimRight(ipAPIBaseURL, "/"), url.PathEscape(ipAddr.String()))
		var res struct {
			Status     string `json:"status"`
			Message    string `json:"message"`
			Country    string `json:"country"`
			RegionName string `json:"regionName"`
			City       string `json:"city"`
			Timezone   string `json:"timezone"`
			ISP        string `json:"isp"`
			Org        string `json:"org"`
			AS         string `json:"as"`
			Reverse    string `json:"reverse"`
			Query      string `json:"query"`
		}
		if err := freeAPIGetJSON(ctx, endpoint, &res); err != nil {
			return reply(ctx, command.Reply{Text: "Couldn't reach IP geolocation service right now."})
		}
		if res.Status != "success" {
			msgText := res.Message
			if msgText == "" {
				msgText = "lookup failed"
			}
			return reply(ctx, command.Reply{Text: fmt.Sprintf("IP lookup failed: %s", msgText)})
		}

		var locParts []string
		for _, part := range []string{res.City, res.RegionName, res.Country} {
			if strings.TrimSpace(part) != "" {
				locParts = append(locParts, strings.TrimSpace(part))
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "*IP:* %s", res.Query)
		if len(locParts) > 0 {
			fmt.Fprintf(&b, "\n*Location:* %s", strings.Join(locParts, ", "))
		}
		if res.Timezone != "" {
			fmt.Fprintf(&b, "\n*Timezone:* %s", res.Timezone)
		}
		if res.ISP != "" {
			fmt.Fprintf(&b, "\n*ISP:* %s", res.ISP)
		}
		if res.Org != "" && res.Org != res.ISP {
			fmt.Fprintf(&b, "\n*Org:* %s", res.Org)
		}
		if res.AS != "" {
			fmt.Fprintf(&b, "\n*ASN:* %s", res.AS)
		}
		if res.Reverse != "" {
			fmt.Fprintf(&b, "\n*Reverse DNS:* %s", res.Reverse)
		}
		return reply(ctx, command.Reply{Text: b.String()})
	})
}

func isValidDomainTarget(domain string) bool {
	if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, " \t\n") || !strings.Contains(domain, ".") {
		return false
	}
	if _, err := netip.ParseAddr(domain); err == nil {
		return false
	}
	if isBlockedHostname(domain) {
		return false
	}
	for _, r := range domain {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func extractRDAPRegistrar(entities []rdapEntity) string {
	for _, ent := range entities {
		isReg := false
		for _, role := range ent.Roles {
			if strings.EqualFold(role, "registrar") {
				isReg = true
				break
			}
		}
		if isReg && len(ent.VCardArray) >= 2 {
			if props, ok := ent.VCardArray[1].([]any); ok {
				for _, rawProp := range props {
					prop, ok := rawProp.([]any)
					if ok && len(prop) >= 4 && prop[0] == "fn" {
						if name, ok := prop[3].(string); ok && strings.TrimSpace(name) != "" {
							return strings.TrimSpace(name)
						}
					}
				}
			}
		}
	}
	return ""
}

type rdapEntity struct {
	Roles      []string `json:"roles"`
	VCardArray []any    `json:"vcardArray"`
}

func dnsCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "dns <domain>", "Inspect DNS records & RDAP registration"))})
	}
	domain := normalizeHostTarget(args[0])
	if !isValidDomainTarget(domain) {
		return reply(ctx, command.Reply{Text: "Provide a valid public domain name (e.g. example.com)."})
	}

	return withProgress(ctx, msg, reply, "NETWORK", "Querying DNS & RDAP…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		addrs, _ := lookupIPAddrs(dctx, domain)
		var ipStrs []string
		for _, a := range addrs {
			if isPublicAddr(a) {
				ipStrs = append(ipStrs, a.Unmap().String())
			}
			if len(ipStrs) >= 4 {
				break
			}
		}

		var mxHosts []string
		if mxs, err := lookupMXAddrs(dctx, domain); err == nil {
			for _, mx := range mxs {
				mxHosts = append(mxHosts, strings.TrimSuffix(mx.Host, "."))
				if len(mxHosts) >= 3 {
					break
				}
			}
		}

		var nsHosts []string
		if nss, err := lookupNSAddrs(dctx, domain); err == nil {
			for _, ns := range nss {
				nsHosts = append(nsHosts, strings.TrimSuffix(ns.Host, "."))
			}
			sort.Strings(nsHosts)
			if len(nsHosts) > 3 {
				nsHosts = nsHosts[:3]
			}
		}

		var rdap struct {
			LDHName string       `json:"ldhName"`
			Status  []string     `json:"status"`
			Entities []rdapEntity `json:"entities"`
			Events  []struct {
				Action string `json:"eventAction"`
				Date   string `json:"eventDate"`
			} `json:"events"`
		}
		rdapErr := freeAPIGetJSON(ctx, strings.TrimRight(rdapBaseURL, "/")+"/domain/"+url.PathEscape(domain), &rdap)

		if len(ipStrs) == 0 && len(mxHosts) == 0 && len(nsHosts) == 0 && rdapErr != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("No DNS or RDAP records found for %q.", domain)})
		}

		var sections []string
		var regRows []string
		regRows = append(regRows, "*Domain:* "+domain)
		if rdapErr == nil {
			if reg := extractRDAPRegistrar(rdap.Entities); reg != "" {
				regRows = append(regRows, "*Registrar:* "+reg)
			}
			var created, expires string
			for _, ev := range rdap.Events {
				date := ev.Date
				if len(date) >= 10 {
					date = date[:10]
				}
				switch strings.ToLower(ev.Action) {
				case "registration":
					created = date
				case "expiration":
					expires = date
				}
			}
			if created != "" {
				regRows = append(regRows, "*Registered:* "+created)
			}
			if expires != "" {
				regRows = append(regRows, "*Expires:* "+expires)
			}
			if len(rdap.Status) > 0 {
				limit := min(2, len(rdap.Status))
				regRows = append(regRows, "*Status:* "+strings.Join(rdap.Status[:limit], ", "))
			}
		}
		sections = append(sections, commandSection("Registration", regRows...))

		var dnsRows []string
		if len(ipStrs) > 0 {
			dnsRows = append(dnsRows, "*A/AAAA:* "+strings.Join(ipStrs, ", "))
		}
		if len(nsHosts) > 0 {
			dnsRows = append(dnsRows, "*NS:* "+strings.Join(nsHosts, ", "))
		}
		if len(mxHosts) > 0 {
			dnsRows = append(dnsRows, "*MX:* "+strings.Join(mxHosts, ", "))
		}
		if len(dnsRows) > 0 {
			sections = append(sections, commandSection("DNS Records", dnsRows...))
		}

		return reply(ctx, command.Reply{Text: strings.Join(sections, "\n\n")})
	})
}
