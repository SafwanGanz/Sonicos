package plugins

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func init() {
	command.Register(command.Command{
		Name:         "ig",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"insta", "instagram"},
		Category:     "Media",
		Description:  "Download Instagram posts, carousels, reels, or stories. Usage: !ig <url>",
		Handler:      instagramHandler,
	})
	command.Register(command.Command{
		Name:         "story",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"stories", "igstory"},
		Category:     "Media",
		Description:  "Download Instagram stories by username or URL. Usage: !story <username_or_url>",
		Handler:      storyHandler,
	})
}

func instagramHandler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	usage := commandSection("Usage", guideRow(botPrefix(), "ig <instagram_url>", "Download an Instagram post, reel, or story"))
	if len(args) == 0 {
		return reply(ctx, command.Reply{Text: usage})
	}

	rawURL := strings.TrimSpace(args[0])
	if rawURL == "" {
		return reply(ctx, command.Reply{Text: usage})
	}

	return withProgress(ctx, message, reply, "DOWNLOADER", "Preparing download…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		safeURL, err := validateMediaURL(ctx, rawURL)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
		}
		parsed, _ := url.Parse(safeURL)
		host := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(parsed.Hostname(), "www."), "m."))
		if host != "instagram.com" {
			return reply(ctx, command.Reply{Text: "Please provide a valid Instagram URL"})
		}

		return downloadValidatedURL(ctx, message, safeURL, "", reply)
	})
}

func storyHandler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return reply(ctx, command.Reply{Text: commandSection("Usage", guideRow(botPrefix(), "story <instagram_username_or_url>", "Download Instagram stories"))})
	}

	rawTarget := args[0]
	return withProgress(ctx, message, reply, "DOWNLOADER", "Preparing download…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		targetURL, err := normalizeStoryTarget(rawTarget)
		if err != nil {
			return reply(ctx, command.Reply{Text: err.Error()})
		}

		safeURL, err := validateMediaURL(ctx, targetURL)
		if err != nil {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Invalid URL: %v", err)})
		}

		return handleGalleryOrVideoFallback(ctx, message, safeURL, reply)
	})
}
