package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/shazam"
)

func init() {
	command.Register(command.Command{Name: "shazam", Aliases: []string{"recognize"}, Category: "Utilities", Description: "Identify music from a replied audio or video clip (free Shazam)", ReplySection: "MUSIC RECOGNITION", Handler: recognizeCmd})
}

var shazamHTTPClient = shazam.NewHTTPClient()

type songMatch struct {
	Title    string
	Artist   string
	SongLink string `json:"song_link"`
}

func recognizeCmd(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	send := func(text string) error { return reply(ctx, command.Reply{Text: text}) }
	src := msg.MediaSource
	if src == nil {
		src = msg.QuotedMedia
	}
	if src == nil || msg.IsViewOnce || msg.QuotedViewOnce {
		return send("Reply to regular audio or video to identify the song.")
	}
	if msg.ModerationStore != nil {
		count, err := msg.ModerationStore.IncrementRate(ctx, msg.Chat, "recognition", msg.Sender, 60)
		if err != nil || count > 3 {
			return send("Music recognition is busy. Please try again in a minute.")
		}
	}

	return withProgress(ctx, msg, reply, "MUSIC RECOGNITION", "Listening to clip…", "", func(ctx context.Context, reply command.ReplyFunc) error {
		att, err := src.Download(ctx)
		if err != nil || (att.Kind != command.MediaAudio && att.Kind != command.MediaVideo) || len(att.Data) > 24<<20 {
			return reply(ctx, command.Reply{Text: "Use an audio or video file up to 24 MiB."})
		}

		work, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()

		ff := exec.CommandContext(work, ffmpegBinary(), "-nostdin", "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-t", "36", "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
		ff.Stdin = bytes.NewReader(att.Data)
		pcm, err := ff.Output()
		if err != nil || len(pcm) == 0 {
			return reply(ctx, command.Reply{Text: "Couldn't extract audio. Try a shorter clip or check FFmpeg."})
		}

		match, err := shazam.RecognizePCM16LE(work, shazamHTTPClient, pcm)
		if err != nil {
			slog.Warn("shazam recognition failed", "error", err)
			if token := strings.TrimSpace(os.Getenv("AUDD_API_TOKEN")); token != "" {
				if auddMatch := tryAudDFallback(work, token, att.Data); auddMatch != nil {
					return reply(ctx, command.Reply{Text: formatSongMatch(auddMatch.Title, auddMatch.Artist, auddMatch.SongLink)})
				}
			}
			return reply(ctx, command.Reply{Text: "Couldn't identify the clip right now. Please try again."})
		}
		if match == nil {
			return reply(ctx, command.Reply{Text: "No match. Try a clearer section of the song."})
		}
		links := resolveCrossPlatformLinksForMatch(work, match)
		return reply(ctx, command.Reply{Text: formatMusicLinksCard(links)})
	})
}

func formatSongMatch(title, artist, link string) string {
	lines := []string{fmt.Sprintf("🎵 *%s*", strings.TrimSpace(title))}
	if strings.TrimSpace(artist) != "" {
		lines = append(lines, strings.TrimSpace(artist))
	}
	if strings.TrimSpace(link) != "" {
		lines = append(lines, strings.TrimSpace(link))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func tryAudDFallback(ctx context.Context, token string, mediaData []byte) *songMatch {
	ff := exec.CommandContext(ctx, ffmpegBinary(), "-nostdin", "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-t", "12", "-vn", "-ac", "1", "-ar", "44100", "-b:a", "96k", "-f", "mp3", "pipe:1")
	ff.Stdin = bytes.NewReader(mediaData)
	clip, err := ff.Output()
	if err != nil || len(clip) == 0 {
		return nil
	}
	m, err := identifySong(ctx, shazamHTTPClient, token, clip)
	if err != nil {
		return nil
	}
	return m
}

func identifySong(ctx context.Context, client *http.Client, token string, clip []byte) (*songMatch, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("api_token", token); err != nil {
		return nil, err
	}
	part, err := form.CreateFormFile("file", "sample.mp3")
	if err != nil {
		return nil, err
	}
	if _, err = part.Write(clip); err != nil {
		return nil, err
	}
	if err = form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.audd.io/", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var data struct {
		Status string
		Result *songMatch
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data) != nil || data.Status != "success" {
		return nil, errors.New("recognition failed")
	}
	return data.Result, nil
}
