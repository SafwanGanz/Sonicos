package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

var autoDLURLRe = regexp.MustCompile(`https?://[^\s<>()]+`)

func init() {
	command.Register(command.Command{
		Name:         "autodl",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"autolinkdl", "autodownload"},
		Category:     "Media",
		Description:  "Toggle automatic media link downloads in this chat (default off): !autodl [on|off|status]",
		Handler:      autoDLCmd,
	})
	command.Watch(watchAutoDL)
	command.WatchDM(watchAutoDL)
}

func autoDLCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Auto-download settings storage is unavailable right now."})
	}
	if msg.Group {
		if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); err != nil || !ok {
			return err
		}
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Couldn't load auto-download settings."})
	}
	p := botPrefix()
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"*Auto-Downloader:* %s\n*Links:* Reels, TikTok, X, Shorts, Threads & Reddit\n\n%s",
				boolLabel(shields.AutoDL, "ON", "OFF"),
				commandSection("Usage",
					guideRow(p, "autodl on", "Enable automatic media downloads"),
					guideRow(p, "autodl off", "Disable automatic media downloads"),
				),
			),
		})
	}
	enable, ok := parseOnOff(args[0])
	if !ok {
		return reply(ctx, command.Reply{
			Text: commandSection("Usage",
				guideRow(p, "autodl on", "Enable automatic media downloads"),
				guideRow(p, "autodl off", "Disable automatic media downloads"),
				guideRow(p, "autodl status", "Show current status"),
			),
		})
	}
	val := "0"
	if enable {
		val = "1"
	}
	if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "auto_dl", val); err != nil {
		return reply(ctx, command.Reply{Text: "Failed to save auto-download setting."})
	}
	if enable {
		return reply(ctx, command.Reply{Text: "✅ Auto-download *enabled* for social media links in this chat."})
	}
	return reply(ctx, command.Reply{Text: "Auto-download *disabled* for this chat."})
}

func watchAutoDL(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	if msg.FromMe || msg.ModerationStore == nil || msg.PollVote != nil || msg.Text == "" {
		return nil
	}
	if owner.IsPrivate() && !owner.IsAuthorized(msg.FromMe, msg.Sender, msg.SenderAlt) {
		return nil
	}
	if p := botPrefix(); p != "" && strings.HasPrefix(strings.TrimSpace(msg.Text), p) {
		return nil
	}

	candidate := extractAutoDLURL(msg.Text)
	if candidate == "" {
		return nil
	}

	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil || !shields.AutoDL {
		return nil
	}
	if msg.Group {
		if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil && !cfg.BotEnabled {
			return nil
		}
	}

	sum := sha256.Sum256([]byte(candidate))
	urlKey := hex.EncodeToString(sum[:8])
	if count, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "autodl_url", urlKey, 60); count > 1 {
		return nil
	}
	if chatCount, _ := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "autodl_chat", "all", 10); chatCount > 2 {
		return nil
	}

	safeURL, err := validateMediaURL(ctx, candidate)
	if err != nil {
		return nil
	}
	return executeAutoDL(ctx, safeURL, reply)
}

func extractAutoDLURL(text string) string {
	for _, raw := range autoDLURLRe.FindAllString(text, -1) {
		cleaned := strings.TrimRight(raw, ".,;:!?)'\"")
		if isSupportedAutoDLHost(cleaned) {
			return cleaned
		}
	}
	return ""
}

func isSupportedAutoDLHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(u.Hostname(), "www."), "m."))
	pathLow := strings.ToLower(u.Path)
	if pathLow == "" || pathLow == "/" {
		return false
	}
	switch host {
	case "instagram.com", "instagr.am":
		return strings.HasPrefix(pathLow, "/p/") || strings.HasPrefix(pathLow, "/reel") || strings.HasPrefix(pathLow, "/tv/") || strings.HasPrefix(pathLow, "/s/")
	case "tiktok.com", "vm.tiktok.com", "vt.tiktok.com":
		return true
	case "x.com", "twitter.com":
		return strings.Contains(pathLow, "/status/")
	case "youtube.com", "youtu.be":
		if host == "youtu.be" {
			return len(strings.Trim(pathLow, "/")) >= 4
		}
		return strings.HasPrefix(pathLow, "/shorts/")
	case "reddit.com", "old.reddit.com", "v.redd.it":
		return strings.Contains(pathLow, "/comments/") || strings.Contains(pathLow, "/gallery/") || host == "v.redd.it"
	case "fb.watch", "facebook.com", "threads.net", "threads.com":
		return strings.Contains(pathLow, "/reel") || strings.Contains(pathLow, "/post/") || strings.Contains(pathLow, "/share") || host == "fb.watch"
	default:
		return false
	}
}

func executeAutoDL(ctx context.Context, safeURL string, reply command.ReplyFunc) error {
	reply = command.Command{ReplySection: "DOWNLOADER"}.StyleReply(reply)
	if isProfileFeedURL(safeURL) {
		return nil
	}
	if isGalleryFirstURL(safeURL) {
		if gmeta, gerr := probeGallery(ctx, safeURL); gerr == nil && len(gmeta.Items) > 0 {
			rangeSpec := fmt.Sprintf("1-%d", len(gmeta.Items))
			files, cleanup, derr := downloadGalleryRange(ctx, safeURL, rangeSpec)
			if derr == nil {
				defer cleanup()
				return sendGalleryBatch(ctx, gmeta.Title, "", files, reply)
			}
		}
	}
	opt, _ := presetToOption("video")
	mf, err := downloadOption(ctx, safeURL, opt)
	if err != nil {
		slog.Debug("autodl skipped url", "url", safeURL, "error", err)
		return nil
	}
	defer mf.Close()
	title := hostFallbackTitle(safeURL)
	return sendMediaReply(ctx, mf, opt.Kind, title, fmt.Sprintf("%s\n%s · via Sonicos", title, opt.Label), reply)
}
