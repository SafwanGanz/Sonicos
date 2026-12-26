package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
)

const (
	banCheckerAPIURL          = "https://whatsbancheck.vercel.app/v1/check"
	maxBanCheckerResponseSize = 1 << 20
)

var banCheckerHTTPClient = &http.Client{Timeout: 8 * time.Second}

type banCheckResult struct {
	Number     string          `json:"number"`
	Status     string          `json:"status"`
	Reason     string          `json:"reason"`
	BanTime    json.RawMessage `json:"ban_time"`
	BanReason  json.RawMessage `json:"ban_reason"`
	AppealTime json.RawMessage `json:"appeal_time"`
	CheckedAt  json.RawMessage `json:"checked_at"`
	Credit     string          `json:"credit"`
}

func init() {
	command.Register(command.Command{
		Name:        "bancheck",
		Category:    "Utilities",
		Description: "Check the ban status of your own WhatsApp number",
		Handler:     banCheckSelf,
	})
	command.Register(command.Command{
		Name:        "statsban",
		Category:    "Utilities",
		Description: "Check a phone number's ban status and return a status card",
		Handler:     banCheckNumber,
	})
}

func banCheckSelf(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	prefix := botPrefix()
	var number string
	for _, candidate := range []string{msg.SenderAlt, msg.Sender} {
		if parsed, err := normalizeBanCheckNumber(candidate); err == nil {
			number = parsed
			break
		}
	}
	if number == "" {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("I couldn't find your phone number. Use `%sstatsban <number>` to check a number directly.", prefix)})
	}
	return runBanCheck(ctx, number, false, reply)
}

func banCheckNumber(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	prefix := botPrefix()
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sstatsban <number>`", prefix)})
	}
	number, err := normalizeBanCheckNumber(strings.Join(args, " "))
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid phone number. Include the country code, for example `%sstatsban +919562123456`.", prefix)})
	}
	return runBanCheck(ctx, number, true, reply)
}

func runBanCheck(ctx context.Context, number string, includeCard bool, reply command.ReplyFunc) error {
	apiKey := strings.TrimSpace(os.Getenv("WHATSBANCHECK_API_KEY"))
	if apiKey == "" {
		return reply(ctx, command.Reply{Text: "Ban checker is not configured. Set `WHATSBANCHECK_API_KEY` to enable it."})
	}

	result, err := fetchBanCheck(ctx, banCheckerHTTPClient, banCheckerEndpoint(), apiKey, number)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ Ban-check API request failed: %v", err)})
	}
	caption, err := formatBanCheckResult(result, number)
	if err != nil {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ Could not format ban-check times: %v", err)})
	}
	if !includeCard {
		return reply(ctx, command.Reply{Text: caption})
	}
	data, thumb, width, height, err := welcomecard.GenerateBanCheckCardJPEG(number, banCheckCardStatus(result.Status), banCheckCardTimestamp(result, time.Now()))
	if err != nil {
		slog.Warn("render ban-check status card failed", "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("%s\n\n⚠️ Card rendering failed: %v", caption, err)})
	}
	return reply(ctx, command.Reply{Image: &command.ImageReply{
		Data:     data,
		Thumb:    thumb,
		MIMEType: "image/jpeg",
		Width:    uint32(width),
		Height:   uint32(height),
		Caption:  caption,
	}})
}

func banCheckCardStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "banned":
		return "BANNED"
	case "not banned", "registered":
		return "ACTIVE"
	default:
		return "UNKNOWN"
	}
}

func banCheckCardTimestamp(result banCheckResult, fallback time.Time) time.Time {
	for _, raw := range []json.RawMessage{result.BanTime, result.CheckedAt} {
		if timestamp, ok := parseBanCheckResultTime(raw); ok {
			return timestamp
		}
	}
	return fallback
}

func banCheckerEndpoint() string {
	if endpoint := strings.TrimSpace(os.Getenv("WHATSBANCHECK_API_URL")); endpoint != "" {
		return endpoint
	}
	return banCheckerAPIURL
}

func fetchBanCheck(ctx context.Context, client *http.Client, endpoint, apiKey, number string) (banCheckResult, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return banCheckResult{}, fmt.Errorf("invalid ban-check API endpoint")
	}
	query := u.Query()
	query.Set("number", number)
	query.Set("refresh", "1")
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return banCheckResult{}, err
	}
	req.Header.Set("X-API-Key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return banCheckResult{}, fmt.Errorf("request could not be completed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return banCheckResult{}, fmt.Errorf("API returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBanCheckerResponseSize+1))
	if err != nil {
		return banCheckResult{}, fmt.Errorf("could not read API response: %w", err)
	}
	if len(body) > maxBanCheckerResponseSize {
		return banCheckResult{}, fmt.Errorf("API response exceeded the size limit")
	}

	var result banCheckResult
	if err := json.Unmarshal(body, &result); err != nil {
		return banCheckResult{}, fmt.Errorf("invalid API response: %w", err)
	}
	if strings.TrimSpace(result.Status) == "" {
		return banCheckResult{}, fmt.Errorf("API response did not include a status")
	}
	if strings.TrimSpace(result.Number) == "" {
		result.Number = number
	}
	return result, nil
}

func formatBanCheckResult(result banCheckResult, requestedNumber string) (string, error) {
	location, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return "", fmt.Errorf("load Asia/Kolkata timezone: %w", err)
	}
	number := strings.TrimSpace(result.Number)
	if number == "" {
		number = requestedNumber
	}
	reason := strings.TrimSpace(result.Reason)
	if reason == "" {
		reason = "—"
	}
	text := fmt.Sprintf(
		"🔎 *WhatsApp Ban Check*\n> *Number:* `%s`\n> *Status:* %s\n> *Reason:* %s\n> *Ban time:* %s\n> *Ban reason:* %s\n> *Appeal time:* %s",
		number,
		strings.TrimSpace(result.Status),
		reason,
		formatBanCheckTimestamp(result.BanTime, location),
		formatBanCheckField(result.BanReason),
		formatBanCheckTimestamp(result.AppealTime, location),
	)
	if credit := strings.TrimSpace(result.Credit); credit != "" {
		text += "\n> *API:* " + credit
	}
	return text, nil
}

func formatBanCheckField(raw json.RawMessage) string {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return "—"
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		if strings.TrimSpace(value) == "" {
			return "—"
		}
		return value
	}
	return string(raw)
}

func formatBanCheckTimestamp(raw json.RawMessage, location *time.Location) string {
	if timestamp, ok := parseBanCheckResultTime(raw); ok {
		return timestamp.In(location).Format("02 Jan 2006, 03:04 PM")
	}
	return formatBanCheckField(raw)
}

func parseBanCheckResultTime(raw json.RawMessage) (time.Time, bool) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return time.Time{}, false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		value = strings.TrimSpace(value)
		if value == "" {
			return time.Time{}, false
		}
		return parseBanCheckTimestamp(value)
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return parseBanCheckUnixTimestamp(number.String())
	}
	return time.Time{}, false
}

func parseBanCheckTimestamp(value string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC1123Z,
		time.RFC1123,
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05.999999999 -07:00",
	} {
		if timestamp, err := time.Parse(layout, value); err == nil {
			return timestamp, true
		}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02",
	} {
		if timestamp, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return timestamp, true
		}
	}
	return parseBanCheckUnixTimestamp(value)
}

func parseBanCheckUnixTimestamp(value string) (time.Time, bool) {
	unix, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	switch {
	case unix >= 1_000_000_000_000_000_000 || unix <= -1_000_000_000_000_000_000:
		return time.Unix(0, unix), true
	case unix >= 1_000_000_000_000_000 || unix <= -1_000_000_000_000_000:
		return time.UnixMicro(unix), true
	case unix >= 1_000_000_000_000 || unix <= -1_000_000_000_000:
		return time.UnixMilli(unix), true
	default:
		return time.Unix(unix, 0), true
	}
}

func normalizeBanCheckNumber(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if at := strings.LastIndex(value, "@"); at >= 0 {
		value = value[:at]
	}
	if colon := strings.Index(value, ":"); colon >= 0 {
		value = value[:colon]
	}
	value = strings.TrimSpace(value)
	var normalized strings.Builder
	digitCount := 0
	for i, r := range value {
		switch {
		case r >= '0' && r <= '9':
			normalized.WriteRune(r)
			digitCount++
		case r == '+' && i == 0:
			normalized.WriteRune(r)
		case unicode.IsSpace(r) || r == '-' || r == '(' || r == ')':
		default:
			return "", fmt.Errorf("invalid character in phone number")
		}
	}
	if digitCount < 7 || digitCount > 15 {
		return "", fmt.Errorf("phone number must contain 7 to 15 digits")
	}
	return normalized.String(), nil
}
