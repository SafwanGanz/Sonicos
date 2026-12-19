package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	_ "golang.org/x/image/webp"
	"rsc.io/qr"
)

func init() {
	for _, cmd := range []command.Command{
		{
			Name:        "tr",
			Aliases:     []string{"translate"},
			Category:    "Utilities",
			Description: "Translate text or a replied message: !tr <lang> [text]",
			Handler:     translateCmd,
		},
		{
			Name:        "lyrics",
			Aliases:     []string{"lyric"},
			Category:    "Utilities",
			Description: "Look up song lyrics via LRCLIB: !lyrics <song name>",
			Handler:     lyricsCmd,
		},
		{
			Name:        "weather",
			Aliases:     []string{"wttr"},
			Category:    "Utilities",
			Description: "Check current weather and 3-day outlook: !weather <city>",
			Handler:     weatherCmd,
		},
		{
			Name:        "wiki",
			Aliases:     []string{"wikipedia"},
			Category:    "Utilities",
			Description: "Search Wikipedia summaries: !wiki <topic>",
			Handler:     wikiCmd,
		},
		{
			Name:        "calc",
			Aliases:     []string{"math"},
			Category:    "Utilities",
			Description: "Evaluate a mathematical expression: !calc (2+3)*sqrt(16)",
			Handler:     calcCmd,
		},
		{
			Name:        "qr",
			Aliases:     []string{"qrcode"},
			Category:    "Utilities",
			Description: "Generate a QR code PNG from text or a URL: !qr <text>",
			Handler:     qrCmd,
		},
		{
			Name:        "readqr",
			Aliases:     []string{"scanqr"},
			Category:    "Utilities",
			Description: "Decode a QR code from an attached or replied image",
			Handler:     readQRCmd,
		},
		{
			Name:        "vcf",
			Aliases:     []string{"contacts"},
			Category:    "Group (Admins)",
			Description: "Export group members as a .vcf vCard contact file",
			Handler:     vcfCmd,
		},
		{
			Name:        "telesticker",
			Aliases:     []string{"tgsticker", "tgs"},
			Category:    "Media & Stickers",
			Description: "Import stickers from a Telegram sticker pack: !telesticker <url|name> [count]",
			Handler:     teleStickerCmd,
		},
	} {
		command.Register(cmd)
	}
}

var utilHTTPClient = &http.Client{Timeout: 20 * time.Second}

func utilGetJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "SonicosBot/1.0 (+https://github.com/SafwanGanz/Sonicos)")
	resp, err := utilHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func translateCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%str <lang_code> <text>` (or reply to a message with `%str <lang_code>`)", p, p)})
	}
	targetLang := strings.ToLower(strings.TrimSpace(args[0]))
	text := strings.TrimSpace(strings.Join(args[1:], " "))
	if text == "" {
		text = strings.TrimSpace(msg.QuotedText)
	}
	if text == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Provide text or reply to a message: `%str es Hello world`", p)})
	}

	endpoint := fmt.Sprintf("https://translate.googleapis.com/translate_a/single?client=gtx&sl=auto&tl=%s&dt=t&q=%s",
		url.QueryEscape(targetLang), url.QueryEscape(text))
	var raw []any
	if err := utilGetJSON(ctx, endpoint, &raw); err == nil && len(raw) > 0 {
		if segs, ok := raw[0].([]any); ok {
			var b strings.Builder
			for _, seg := range segs {
				if arr, ok := seg.([]any); ok && len(arr) > 0 {
					if piece, ok := arr[0].(string); ok {
						b.WriteString(piece)
					}
				}
			}
			srcLang := "auto"
			if len(raw) > 2 {
				if sl, ok := raw[2].(string); ok && sl != "" {
					srcLang = sl
				}
			}
			translated := strings.TrimSpace(b.String())
			if translated != "" {
				return reply(ctx, command.Reply{
					VerbatimText: true, Text: fmt.Sprintf("🌐 *Translation* _(%s → %s)_\n\n%s", srcLang, targetLang, translated),
				})
			}
		}
	}

	// Fallback to configured AI provider if public Google Translate endpoint fails.
	res, err := ai.Default().Ask(ctx, ai.ChatRequest{
		Prompt:       fmt.Sprintf("Translate the following text into language %q. Return only the translated text:\n\n%s", targetLang, text),
		SystemPrompt: "You are a precise translator. Output only the translation.",
	})
	if err != nil {
		return reply(ctx, command.Reply{Text: "Translation service is currently unavailable."})
	}
	return reply(ctx, command.Reply{
		VerbatimText: true, Text: fmt.Sprintf("🌐 *Translation* _(→ %s)_\n\n%s", targetLang, res.Text),
	})
}

func lyricsCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%slyrics <song name>`", botPrefix())})
	}
	var results []struct {
		TrackName   string `json:"trackName"`
		ArtistName  string `json:"artistName"`
		AlbumName   string `json:"albumName"`
		PlainLyrics string `json:"plainLyrics"`
	}
	endpoint := "https://lrclib.net/api/search?q=" + url.QueryEscape(query)
	if err := utilGetJSON(ctx, endpoint, &results); err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't search lyrics right now: %v", err)})
	}
	for _, r := range results {
		text := strings.TrimSpace(r.PlainLyrics)
		if text == "" {
			continue
		}
		if len([]rune(text)) > 3500 {
			text = string([]rune(text)[:3490]) + "\n…"
		}
		header := fmt.Sprintf("🎵 *%s* — _%s_", r.TrackName, r.ArtistName)
		if strings.TrimSpace(r.AlbumName) != "" {
			header += fmt.Sprintf("\nAlbum: _%s_", r.AlbumName)
		}
		return reply(ctx, command.Reply{VerbatimText: true, Text: header + "\n\n" + text})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("No lyrics found for %q.", query)})
}

func weatherCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	city := strings.TrimSpace(strings.Join(args, " "))
	if city == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sweather <city>`", botPrefix())})
	}
	var geo struct {
		Results []struct {
			Name      string  `json:"name"`
			Country   string  `json:"country"`
			Admin1    string  `json:"admin1"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	geoURL := "https://geocoding-api.open-meteo.com/v1/search?count=1&language=en&format=json&name=" + url.QueryEscape(city)
	if err := utilGetJSON(ctx, geoURL, &geo); err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Weather lookup failed: %v", err)})
	}
	if len(geo.Results) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Could not find location %q.", city)})
	}
	loc := geo.Results[0]

	var fc struct {
		Current struct {
			Temp        float64 `json:"temperature_2m"`
			Apparent    float64 `json:"apparent_temperature"`
			Humidity    int     `json:"relative_humidity_2m"`
			WindSpeed   float64 `json:"wind_speed_10m"`
			WeatherCode int     `json:"weather_code"`
		} `json:"current"`
		Daily struct {
			Time        []string  `json:"time"`
			WeatherCode []int     `json:"weather_code"`
			TempMax     []float64 `json:"temperature_2m_max"`
			TempMin     []float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	fcURL := fmt.Sprintf(
		"https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&current=temperature_2m,apparent_temperature,relative_humidity_2m,wind_speed_10m,weather_code&daily=weather_code,temperature_2m_max,temperature_2m_min&forecast_days=3&timezone=auto",
		loc.Latitude, loc.Longitude,
	)
	if err := utilGetJSON(ctx, fcURL, &fc); err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Forecast fetch failed: %v", err)})
	}

	place := loc.Name
	if loc.Admin1 != "" && !strings.EqualFold(loc.Admin1, loc.Name) {
		place += ", " + loc.Admin1
	}
	if loc.Country != "" {
		place += ", " + loc.Country
	}

	var b strings.Builder
	fmt.Fprintf(&b, "🌤️ *Weather — %s*\n", place)
	fmt.Fprintf(&b, "> *Condition:* %s\n", wmoLabel(fc.Current.WeatherCode))
	fmt.Fprintf(&b, "> *Temp:* %.1f°C _(feels like %.1f°C)_\n", fc.Current.Temp, fc.Current.Apparent)
	fmt.Fprintf(&b, "> *Humidity:* %d%% · *Wind:* %.1f km/h", fc.Current.Humidity, fc.Current.WindSpeed)
	if len(fc.Daily.Time) > 0 {
		b.WriteString("\n\n*3-Day Outlook*")
		for i := 0; i < len(fc.Daily.Time) && i < 3; i++ {
			var tMin, tMax float64
			var code int
			if i < len(fc.Daily.TempMin) {
				tMin = fc.Daily.TempMin[i]
			}
			if i < len(fc.Daily.TempMax) {
				tMax = fc.Daily.TempMax[i]
			}
			if i < len(fc.Daily.WeatherCode) {
				code = fc.Daily.WeatherCode[i]
			}
			fmt.Fprintf(&b, "\n• `%s`: %.0f°–%.0f°C · %s", fc.Daily.Time[i], tMin, tMax, wmoLabel(code))
		}
	}
	return reply(ctx, command.Reply{Text: b.String()})
}

func wmoLabel(code int) string {
	switch code {
	case 0:
		return "Clear sky"
	case 1, 2, 3:
		return "Partly cloudy"
	case 45, 48:
		return "Foggy"
	case 51, 53, 55, 56, 57:
		return "Drizzle"
	case 61, 63, 65, 66, 67:
		return "Rain"
	case 71, 73, 75, 77:
		return "Snow"
	case 80, 81, 82:
		return "Rain showers"
	case 85, 86:
		return "Snow showers"
	case 95, 96, 99:
		return "Thunderstorm"
	default:
		return "Variable"
	}
}

func wikiCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%swiki <topic>`", botPrefix())})
	}
	type wikiSummary struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Extract     string `json:"extract"`
		ContentURLs struct {
			Desktop struct {
				Page string `json:"page"`
			} `json:"desktop"`
		} `json:"content_urls"`
	}
	slug := strings.ReplaceAll(query, " ", "_")
	var sum wikiSummary
	err := utilGetJSON(ctx, "https://en.wikipedia.org/api/rest_v1/page/summary/"+url.PathEscape(slug), &sum)
	if err != nil || strings.TrimSpace(sum.Extract) == "" {
		// Search fallback for best matching page title.
		var searchRes struct {
			Query struct {
				Search []struct {
					Title string `json:"title"`
				} `json:"search"`
			} `json:"query"`
		}
		sURL := "https://en.wikipedia.org/w/api.php?action=query&list=search&utf8=1&format=json&srlimit=1&srsearch=" + url.QueryEscape(query)
		if serr := utilGetJSON(ctx, sURL, &searchRes); serr == nil && len(searchRes.Query.Search) > 0 {
			titleSlug := strings.ReplaceAll(searchRes.Query.Search[0].Title, " ", "_")
			err = utilGetJSON(ctx, "https://en.wikipedia.org/api/rest_v1/page/summary/"+url.PathEscape(titleSlug), &sum)
		}
	}
	if err != nil || strings.TrimSpace(sum.Extract) == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("No Wikipedia article found for %q.", query)})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📚 *%s*", sum.Title)
	if sum.Description != "" {
		fmt.Fprintf(&b, "\n_%s_", sum.Description)
	}
	fmt.Fprintf(&b, "\n\n%s", strings.TrimSpace(sum.Extract))
	if sum.ContentURLs.Desktop.Page != "" {
		fmt.Fprintf(&b, "\n\n🔗 %s", sum.ContentURLs.Desktop.Page)
	}
	return reply(ctx, command.Reply{Text: b.String()})
}

func calcCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	expr := strings.TrimSpace(strings.Join(args, " "))
	if expr == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%scalc <expression>` (e.g. `%scalc (2+3)*7`, `sqrt(144)`)", botPrefix(), botPrefix())})
	}
	val, err := evalMathExpr(expr)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
	}
	formatted := strconv.FormatFloat(val, 'f', -1, 64)
	if math.Abs(val) >= 1e15 || (val != 0 && math.Abs(val) < 1e-9) {
		formatted = strconv.FormatFloat(val, 'g', 10, 64)
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("🧮 `%s` = *%s*", expr, formatted)})
}

type mathParser struct {
	s   string
	pos int
}

func evalMathExpr(input string) (float64, error) {
	p := &mathParser{s: input}
	val, err := p.parseAddSub()
	if err != nil {
		return 0, err
	}
	p.skipWS()
	if p.pos < len(p.s) {
		return 0, fmt.Errorf("unexpected token near %q", p.s[p.pos:])
	}
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, fmt.Errorf("result is undefined or infinite")
	}
	return val, nil
}

func (p *mathParser) skipWS() {
	for p.pos < len(p.s) && unicode.IsSpace(rune(p.s[p.pos])) {
		p.pos++
	}
}

func (p *mathParser) parseAddSub() (float64, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return 0, err
	}
	for {
		p.skipWS()
		if p.pos >= len(p.s) {
			return left, nil
		}
		op := p.s[p.pos]
		if op != '+' && op != '-' {
			return left, nil
		}
		p.pos++
		right, err := p.parseMulDiv()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
	}
}

func (p *mathParser) parseMulDiv() (float64, error) {
	left, err := p.parsePower()
	if err != nil {
		return 0, err
	}
	for {
		p.skipWS()
		if p.pos >= len(p.s) {
			return left, nil
		}
		op := p.s[p.pos]
		if op != '*' && op != '/' && op != '%' {
			return left, nil
		}
		p.pos++
		right, err := p.parsePower()
		if err != nil {
			return 0, err
		}
		switch op {
		case '*':
			left *= right
		case '/':
			if right == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			left /= right
		case '%':
			if right == 0 {
				return 0, fmt.Errorf("modulo by zero")
			}
			left = math.Mod(left, right)
		}
	}
}

func (p *mathParser) parsePower() (float64, error) {
	base, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	p.skipWS()
	if p.pos < len(p.s) && p.s[p.pos] == '^' {
		p.pos++
		exp, err := p.parsePower()
		if err != nil {
			return 0, err
		}
		return math.Pow(base, exp), nil
	}
	return base, nil
}

func (p *mathParser) parseUnary() (float64, error) {
	p.skipWS()
	if p.pos < len(p.s) && (p.s[p.pos] == '+' || p.s[p.pos] == '-') {
		op := p.s[p.pos]
		p.pos++
		v, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		if op == '-' {
			return -v, nil
		}
		return v, nil
	}
	return p.parsePrimary()
}

func (p *mathParser) parsePrimary() (float64, error) {
	p.skipWS()
	if p.pos >= len(p.s) {
		return 0, fmt.Errorf("unexpected end of expression")
	}
	if p.s[p.pos] == '(' {
		p.pos++
		val, err := p.parseAddSub()
		if err != nil {
			return 0, err
		}
		p.skipWS()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return 0, fmt.Errorf("missing closing ')'")
		}
		p.pos++
		return val, nil
	}

	start := p.pos
	if (p.s[p.pos] >= '0' && p.s[p.pos] <= '9') || p.s[p.pos] == '.' {
		for p.pos < len(p.s) && ((p.s[p.pos] >= '0' && p.s[p.pos] <= '9') || p.s[p.pos] == '.') {
			p.pos++
		}
		val, err := strconv.ParseFloat(p.s[start:p.pos], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid number %q", p.s[start:p.pos])
		}
		return val, nil
	}

	if unicode.IsLetter(rune(p.s[p.pos])) {
		for p.pos < len(p.s) && (unicode.IsLetter(rune(p.s[p.pos])) || unicode.IsDigit(rune(p.s[p.pos]))) {
			p.pos++
		}
		ident := strings.ToLower(p.s[start:p.pos])
		p.skipWS()
		if p.pos < len(p.s) && p.s[p.pos] == '(' {
			p.pos++
			arg, err := p.parseAddSub()
			if err != nil {
				return 0, err
			}
			p.skipWS()
			if p.pos >= len(p.s) || p.s[p.pos] != ')' {
				return 0, fmt.Errorf("missing ')' after %s(", ident)
			}
			p.pos++
			switch ident {
			case "sqrt":
				if arg < 0 {
					return 0, fmt.Errorf("sqrt of negative number")
				}
				return math.Sqrt(arg), nil
			case "abs":
				return math.Abs(arg), nil
			case "sin":
				return math.Sin(arg), nil
			case "cos":
				return math.Cos(arg), nil
			case "tan":
				return math.Tan(arg), nil
			case "log", "log10":
				if arg <= 0 {
					return 0, fmt.Errorf("log of non-positive number")
				}
				return math.Log10(arg), nil
			case "ln":
				if arg <= 0 {
					return 0, fmt.Errorf("ln of non-positive number")
				}
				return math.Log(arg), nil
			case "floor":
				return math.Floor(arg), nil
			case "ceil":
				return math.Ceil(arg), nil
			case "round":
				return math.Round(arg), nil
			default:
				return 0, fmt.Errorf("unknown function %q", ident)
			}
		}
		switch ident {
		case "pi":
			return math.Pi, nil
		case "e":
			return math.E, nil
		default:
			return 0, fmt.Errorf("unknown identifier %q", ident)
		}
	}

	return 0, fmt.Errorf("unexpected character %q", p.s[p.pos])
}

func qrCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	payload := strings.TrimSpace(strings.Join(args, " "))
	if payload == "" {
		payload = strings.TrimSpace(msg.QuotedText)
	}
	if payload == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sqr <text or URL>`", botPrefix())})
	}
	code, err := qr.Encode(payload, qr.M)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't generate QR code: %v", err)})
	}
	const quiet = 4
	const outSize = 512
	modules := code.Size + quiet*2
	cell := outSize / modules
	if cell < 4 {
		cell = 4
	}
	dim := modules * cell
	img := image.NewRGBA(image.Rect(0, 0, dim, dim))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	for y := 0; y < dim; y++ {
		my := y/cell - quiet
		for x := 0; x < dim; x++ {
			mx := x/cell - quiet
			if mx >= 0 && mx < code.Size && my >= 0 && my < code.Size && code.Black(mx, my) {
				img.SetRGBA(x, y, black)
			} else {
				img.SetRGBA(x, y, white)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return reply(ctx, command.Reply{Text: "Failed to encode QR PNG."})
	}
	return reply(ctx, command.Reply{
		Image: &command.ImageReply{
			Data:     buf.Bytes(),
			MIMEType: "image/png",
			Width:    uint32(dim),
			Height:   uint32(dim),
			Caption:  fmt.Sprintf("QR Code (%d chars)", len(payload)),
		},
	})
}

func readQRCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	src := msg.MediaSource
	if src == nil {
		src = msg.QuotedMedia
	}
	if src == nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Attach or reply to a QR code image with `%sreadqr`.", botPrefix())})
	}
	att, err := src.Download(ctx)
	if err != nil || len(att.Data) == 0 {
		return reply(ctx, command.Reply{Text: "Couldn't download that image."})
	}
	img, _, err := image.Decode(bytes.NewReader(att.Data))
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't decode image format."})
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't read image pixels."})
	}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		return reply(ctx, command.Reply{Text: "No readable QR code found in that image."})
	}
	return reply(ctx, command.Reply{
		VerbatimText: true, Text: fmt.Sprintf("🔎 *Decoded QR Code*\n\n%s", res.GetText()),
	})
}

func vcfCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	info, ok, err := requireGroupAdmin(ctx, msg, reply, false)
	if !ok || err != nil {
		return err
	}
	var b strings.Builder
	count := 0
	for _, p := range info.Participants {
		num := jidUser(p.PhoneNumber)
		if num == "" && !strings.HasSuffix(strings.ToLower(p.JID), "@lid") {
			num = jidUser(p.JID)
		}
		if num == "" {
			continue
		}
		name := "+" + num
		if msg.ProfileLookup != nil {
			if resolved := strings.TrimSpace(msg.ProfileLookup.ResolvePublicName(ctx, msg.Chat, p.JID, "")); resolved != "" && resolved != "New Member" {
				name = resolved
			}
		}
		name = strings.NewReplacer("\r", "", "\n", " ", ";", " ").Replace(name)
		fmt.Fprintf(&b, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:%s\r\nTEL;TYPE=CELL:+%s\r\nEND:VCARD\r\n", name, num)
		count++
	}
	if count == 0 {
		return reply(ctx, command.Reply{Text: "No phone numbers could be resolved in this group."})
	}
	safeName := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, info.Name)
	if safeName == "" {
		safeName = "group"
	}
	return reply(ctx, command.Reply{
		Document: &command.DocumentReply{
			Data:     []byte(b.String()),
			MIMEType: "text/vcard",
			FileName: safeName + "_contacts.vcf",
			Title:    info.Name + " Contacts",
			Caption:  fmt.Sprintf("📇 Exported *%d* contacts from *%s*.", count, info.Name),
		},
	})
}

func teleStickerCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		return reply(ctx, command.Reply{
			Text: "🤖 Telegram sticker import requires `TELEGRAM_BOT_TOKEN` in your `.env` / host environment (free from @BotFather on Telegram).",
		})
	}
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%stelesticker <t.me/addstickers/pack | pack_name> [count 1-10]`", p)})
	}
	pack := strings.TrimSpace(args[0])
	pack = strings.TrimPrefix(pack, "https://t.me/addstickers/")
	pack = strings.TrimPrefix(pack, "http://t.me/addstickers/")
	pack = strings.TrimPrefix(pack, "t.me/addstickers/")
	pack = strings.Trim(pack, "/")
	if idx := strings.IndexAny(pack, "?#"); idx >= 0 {
		pack = pack[:idx]
	}
	if pack == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%stelesticker <t.me/addstickers/pack | pack_name> [count]`", p)})
	}
	limit := 5
	if len(args) >= 2 {
		if n, err := strconv.Atoi(strings.TrimSpace(args[1])); err == nil && n >= 1 && n <= 10 {
			limit = n
		}
	}

	var setResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			Title    string `json:"title"`
			Stickers []struct {
				FileID     string `json:"file_id"`
				IsAnimated bool   `json:"is_animated"`
				IsVideo    bool   `json:"is_video"`
			} `json:"stickers"`
		} `json:"result"`
	}
	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/getStickerSet?name=%s", url.PathEscape(token), url.QueryEscape(pack))
	if err := utilGetJSON(ctx, apiURL, &setResp); err != nil || !setResp.OK {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't load Telegram sticker pack %q.", pack)})
	}
	if len(setResp.Result.Stickers) == 0 {
		return reply(ctx, command.Reply{Text: "That Telegram sticker pack is empty."})
	}

	sent := 0
	for _, st := range setResp.Result.Stickers {
		if sent >= limit {
			break
		}
		if st.IsAnimated {
			// Skip TGS Lottie JSON packs that require lottie-to-webp renderer.
			continue
		}
		var fileResp struct {
			OK     bool `json:"ok"`
			Result struct {
				FilePath string `json:"file_path"`
			} `json:"result"`
		}
		fURL := fmt.Sprintf("https://api.telegram.org/bot%s/getFile?file_id=%s", url.PathEscape(token), url.QueryEscape(st.FileID))
		if err := utilGetJSON(ctx, fURL, &fileResp); err != nil || !fileResp.OK || fileResp.Result.FilePath == "" {
			continue
		}
		dlURL := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", url.PathEscape(token), fileResp.Result.FilePath)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			continue
		}
		resp, err := utilHTTPClient.Do(req)
		if err != nil {
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if rerr != nil || len(raw) == 0 {
			continue
		}
		kind := command.MediaImage
		mime := "image/webp"
		if st.IsVideo || strings.HasSuffix(strings.ToLower(fileResp.Result.FilePath), ".webm") {
			kind = command.MediaVideo
			mime = "video/webm"
		}
		converted, cerr := stickerConverter.ToWebP(ctx, command.Attachment{
			Kind:     kind,
			MIMEType: mime,
			Data:     raw,
		})
		if cerr != nil {
			continue
		}
		if err := reply(ctx, command.Reply{Sticker: &converted}); err == nil {
			sent++
		}
	}
	if sent == 0 {
		return reply(ctx, command.Reply{Text: "No convertible static/video stickers were found in that pack (TGS vector packs are unsupported)."})
	}
	return nil
}
