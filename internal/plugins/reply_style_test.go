package plugins

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func TestNewCommandReplyStyles(t *testing.T) {
	t.Cleanup(command.ResetPrefixForTest)
	command.SetCurrentPrefix(".")
	r, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("helpstyle fx community profile rank quiz mathquiz flag scramble emojiquiz answer auto doctor short tasks catchup shazam dl play mp4 mp3 ig story songlink movie tv shorturl expand ip dns") {
		cmd, ok := r.Lookup(name)
		if !ok || cmd.ReplySection == "" {
			t.Fatalf("missing reply style for %s", name)
		}
		for _, token := range append([]string{name}, cmd.Aliases...) {
			t.Run(token, func(t *testing.T) {
				msg := command.Message{Text: botPrefix() + token}
				count := 0
				found, err := r.Dispatch(t.Context(), botPrefix(), msg, func(_ context.Context, result command.Reply) error {
					body := result.Text
					if result.Image != nil {
						body = result.Image.Caption
					}
					if !strings.HasPrefix(body, "*SONICOS // "+cmd.ReplySection+"*\n"+command.MenuRule+"\n\n") || strings.Contains(body, "■ SONICOS") || strings.Contains(body, "_SONICOS_") || strings.Count(body, "*SONICOS // ") != 1 {
						t.Errorf("incorrect reply: %q", body)
					}
					count++
					return nil
				})
				if err != nil || !found || count != 1 {
					t.Fatalf("found=%v replies=%d err=%v", found, count, err)
				}
			})
		}
	}
}

func TestRegisteredReplyRows(t *testing.T) {
	registry, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}
	commands := registry.Commands()
	for _, cmd := range commands {
		capture := cmd.StyleReply(func(_ context.Context, r command.Reply) error {
			for _, body := range []string{r.Text, r.Image.Caption, r.Video.Caption, r.Document.Caption, r.Album.Items[0].Caption} {
				if !strings.HasPrefix(body, "*SONICOS // ") || !strings.HasSuffix(body, "> *Usage:* /example\n> *Example:* /example 2\n> *Error:* Invalid input\n> *Mode:* ON") {
					t.Errorf("%s: %q", cmd.Name, body)
				}
			}
			return nil
		})
		const body = "Usage: /example\nExample: /example 2\nInvalid input\n> *Mode:* ON"
		err := capture(t.Context(), command.Reply{
			Text: body, Image: &command.ImageReply{Caption: body}, Video: &command.VideoReply{Caption: body},
			Document: &command.DocumentReply{Caption: body}, Album: &command.AlbumReply{Items: []command.AlbumItem{{Caption: body}}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("Checked %d registered commands", len(commands))
}

func TestDownloaderCommandsMatchDLStyle(t *testing.T) {
	t.Cleanup(command.ResetPrefixForTest)
	command.SetCurrentPrefix(".")
	r, err := command.Default()
	if err != nil {
		t.Fatal(err)
	}

	dlHeader := "*SONICOS // DOWNLOADER*\n" + command.MenuRule + "\n\n"
	for _, name := range strings.Fields("dl play mp4 mp3 ig story autodl") {
		cmd, ok := r.Lookup(name)
		if !ok || cmd.ReplySection != "DOWNLOADER" {
			t.Fatalf("%s ReplySection = %q, want DOWNLOADER", name, cmd.ReplySection)
		}
	}

	// Empty usage for dl, play, mp4, mp3, ig, story (and aliases) must match DOWNLOADER + Usage guide section.
	for _, name := range strings.Fields("dl play mp4 mp3 ig story") {
		cmd, _ := r.Lookup(name)
		for _, token := range append([]string{name}, cmd.Aliases...) {
			t.Run("usage/"+token, func(t *testing.T) {
				var got command.Reply
				found, err := r.Dispatch(t.Context(), botPrefix(), command.Message{Text: botPrefix() + token}, func(_ context.Context, res command.Reply) error {
					got = res
					return nil
				})
				if err != nil || !found {
					t.Fatalf("dispatch %s failed: found=%v err=%v", token, found, err)
				}
				if !strings.HasPrefix(got.Text, dlHeader) || !strings.Contains(got.Text, "── *Usage* ──\n> `"+botPrefix()) {
					t.Fatalf("unexpected usage reply for %s: %q", token, got.Text)
				}
			})
		}
	}

	// autodl status and invalid arg also use DOWNLOADER + Usage guide section.
	store := openAccessTestStore(t)
	for _, tc := range []string{"autodl status", "autodl invalid"} {
		var got command.Reply
		msg := command.Message{Text: botPrefix() + tc, Chat: "15550001111@s.whatsapp.net", Sender: "15550001111@s.whatsapp.net", ModerationStore: store}
		found, err := r.Dispatch(t.Context(), botPrefix(), msg, func(_ context.Context, res command.Reply) error {
			got = res
			return nil
		})
		if err != nil || !found {
			t.Fatalf("dispatch %s failed: found=%v err=%v", tc, found, err)
		}
		if !strings.HasPrefix(got.Text, dlHeader) || !strings.Contains(got.Text, "── *Usage* ──\n> `"+botPrefix()+"autodl on`") {
			t.Fatalf("unexpected %s reply: %q", tc, got.Text)
		}
	}

	// Progress & caption parity against dl using mock yt-dlp.
	withMockLookup(t, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	tmpDir := t.TempDir()
	mockMP4 := filepath.Join(tmpDir, "clip.mp4")
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=1", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:v", "libx264", "-c:a", "aac", "-shortest", mockMP4).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mock mp4: %v\n%s", err, string(out))
	}
	mockMP3 := filepath.Join(tmpDir, "track.mp3")
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "libmp3lame", mockMP3).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mock mp3: %v\n%s", err, string(out))
	}
	mockBin := filepath.Join(tmpDir, "mock-ytdlp-style")
	script := fmt.Sprintf(`#!/bin/sh
out=""
fmt=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -f) fmt="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$out" ]; then
  case "$fmt" in
    bestaudio*) cp %q "${out%%%%.%%(ext)s}.mp3" ;;
    *) cp %q "${out%%%%.%%(ext)s}.mp4" ;;
  esac
  exit 0
fi
printf '{"title":"Mock Clip","duration":1,"formats":[]}\n'
`, mockMP3, mockMP4)
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock yt-dlp: %v", err)
	}
	origBin := ytdlpBin
	ytdlpBin = mockBin
	t.Cleanup(func() { ytdlpBin = origBin })

	runCmd := func(text string) (statuses []string, videoCap string, gotAudio bool) {
		msg := command.Message{SupportsMessageEdits: true, Text: text}
		found, err := r.Dispatch(t.Context(), botPrefix(), msg, func(_ context.Context, res command.Reply) error {
			if res.Status != nil {
				if res.Status.OnSent != nil {
					res.Status.OnSent("status-1")
				}
				statuses = append(statuses, res.Status.Text)
				return nil
			}
			if res.Video != nil {
				videoCap = res.Video.Caption
			}
			if res.Audio != nil {
				gotAudio = true
			}
			return nil
		})
		if err != nil || !found {
			t.Fatalf("dispatch %q failed: found=%v err=%v", text, found, err)
		}
		return statuses, videoCap, gotAudio
	}

	dlStatuses, dlCap, _ := runCmd(botPrefix() + "dl https://example.com/watch?v=1 video")
	mp4Statuses, mp4Cap, _ := runCmd(botPrefix() + "mp4 https://example.com/watch?v=1")
	if dlCap == "" || mp4Cap != dlCap || strings.Contains(mp4Cap, "📥") {
		t.Fatalf("mp4 caption mismatch: dl=%q mp4=%q", dlCap, mp4Cap)
	}
	if len(mp4Statuses) < 3 || !strings.HasPrefix(mp4Statuses[0], dlHeader) || !strings.Contains(mp4Statuses[len(mp4Statuses)-1], "Ready.") || len(mp4Statuses) != len(dlStatuses) {
		t.Fatalf("mp4 statuses mismatch: dl=%v mp4=%v", dlStatuses, mp4Statuses)
	}

	// executeAutoDL video caption matches dl video caption exactly.
	var autoCap string
	if err := executeAutoDL(t.Context(), "https://example.com/watch?v=1", func(_ context.Context, res command.Reply) error {
		if res.Video != nil {
			autoCap = res.Video.Caption
		}
		return nil
	}); err != nil {
		t.Fatalf("executeAutoDL: %v", err)
	}
	if autoCap != dlCap || strings.Contains(autoCap, "AutoDL") {
		t.Fatalf("executeAutoDL caption mismatch: dl=%q auto=%q", dlCap, autoCap)
	}

	// play <url>, ig <non-ig-url>, and story <bad> emit DOWNLOADER progress status messages.
	playStatuses, _, playAudio := runCmd(botPrefix() + "play https://example.com/watch?v=1")
	if !playAudio || len(playStatuses) < 3 || !strings.HasPrefix(playStatuses[0], dlHeader) || !strings.Contains(playStatuses[len(playStatuses)-1], "Ready.") {
		t.Fatalf("unexpected play progress/audio: audio=%v statuses=%v", playAudio, playStatuses)
	}
	igStatuses, _, _ := runCmd(botPrefix() + "ig https://example.com/not-ig")
	if len(igStatuses) < 2 || !strings.HasPrefix(igStatuses[0], dlHeader) || !strings.Contains(igStatuses[len(igStatuses)-1], "valid Instagram URL") {
		t.Fatalf("unexpected ig error progress: %v", igStatuses)
	}
	storyStatuses, _, _ := runCmd(botPrefix() + "story @")
	if len(storyStatuses) < 2 || !strings.HasPrefix(storyStatuses[0], dlHeader) {
		t.Fatalf("unexpected story error progress: %v", storyStatuses)
	}
}
