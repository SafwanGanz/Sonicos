package plugins

import (
	"context"
	"fmt"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func init() {
	command.Register(command.Command{
		Name:         "mp4",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"ytmp4", "video"},
		Category:     "Media",
		Description:  "Download video as MP4 from 1000+ sites. Usage: !mp4 <url>",
		Handler:      downloadMP4Handler,
	})
	command.Register(command.Command{
		Name:         "mp3",
		ReplySection: "DOWNLOADER",
		Aliases:      []string{"ytmp3", "audio"},
		Category:     "Media",
		Description:  "Download audio/music as MP3 from 1000+ sites. Usage: !mp3 <url>",
		Handler:      downloadMP3Handler,
	})
}

func downloadMP4Handler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	return directDownloadPreset(ctx, message, args, "video", reply)
}

func downloadMP3Handler(ctx context.Context, message command.Message, args []string, reply command.ReplyFunc) error {
	return directDownloadPreset(ctx, message, args, "audio", reply)
}

func directDownloadPreset(ctx context.Context, message command.Message, args []string, preset string, reply command.ReplyFunc) error {
	p := botPrefix()
	var usage string
	switch preset {
	case "video":
		usage = commandSection("Usage", guideRow(p, "mp4 <url>", "Download video as MP4"))
	case "audio":
		usage = commandSection("Usage", guideRow(p, "mp3 <url>", "Download audio as MP3"))
	default:
		usage = commandSection("Usage", guideRow(p, preset+" <url>", "Download media"))
	}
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
		return downloadValidatedURL(ctx, message, safeURL, preset, reply)
	})
}
