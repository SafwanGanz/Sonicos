package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/downloader"
	"github.com/SafwanGanz/Sonicos/internal/functions/media"
)

const (
	maxFileSize        = 2 << 30  // 2 GiB (WhatsApp document limit)
	maxInlineMediaSize = 64 << 20 // 64 MiB (safe WhatsApp playable inline video/audio limit)
	maxRAMReadSize     = 16 << 20 // 16 MiB (populate Data in memory only for small files)
)

// potProviderArgs returns yt-dlp args that enable the bgutil PO-token provider
// when BGUTIL_POT_HOME is set (Docker/Railway). It is a no-op locally, so
// localhost runs without the provider.
func potProviderArgs() []string {
	home := strings.TrimSpace(os.Getenv("BGUTIL_POT_HOME"))
	if home == "" {
		return nil
	}
	return []string{"--extractor-args", "youtubepot-bgutilscript:server_home=" + home}
}

// videoFormatArgs returns the yt-dlp format-selection args for a video request.
// It prefers a progressive (combined) stream, falls back to separate video+audio
// merged by ffmpeg, and never selects an audio-only stream.
func videoFormatArgs() []string {
	return []string{
		"-f", "best[height<=720][vcodec!=none][acodec!=none]/" +
			"bestvideo[height<=720][vcodec!=none]+bestaudio[acodec!=none]/" +
			"best[height<=720][vcodec!=none]",
		"--merge-output-format", "mp4",
		"--recode-video", "mp4",
		"--postprocessor-args", "ffmpeg:-movflags +faststart -c:v libx264 -profile:v high -level 4.0 -preset fast -c:a aac -b:a 128k",
		"--max-filesize", "2G",
	}
}

// audioFormatArgs returns the yt-dlp format-selection args for an audio request.
func audioFormatArgs() []string {
	return []string{
		"-f", "bestaudio[ext=m4a]/bestaudio[ext=webm]/bestaudio",
		"--extract-audio", "--audio-format", "mp3", "--audio-quality", "0",
	}
}

// rejectAudioOnly returns an error when a video was requested but path has no
// video stream (e.g. yt-dlp selected an audio-only format).
func rejectAudioOnly(ctx context.Context, path string, videoRequested bool) error {
	if !videoRequested {
		return nil
	}
	info, err := media.Probe(ctx, path)
	if err != nil {
		return fmt.Errorf("probe failed: %w", err)
	}
	if !info.HasVideo {
		return fmt.Errorf("selected an audio-only stream for a video request")
	}
	return nil
}

// mediaFile is a downloaded, validated, WhatsApp-ready media payload plus its
// probed metadata. Call Close() after uploading/sending to remove its temp dir.
type mediaFile struct {
	Data     []byte
	Path     string
	Size     int64
	MimeType string
	Info     media.Info
	cleanup  func()
}

func (m *mediaFile) Close() {
	if m != nil && m.cleanup != nil {
		m.cleanup()
		m.cleanup = nil
	}
}

// downloadMedia downloads mediaURL to a temp file (size-limited), probes it, and
// normalizes video to a WhatsApp-compatible MP4 when necessary.
func downloadMedia(ctx context.Context, dl *downloader.Downloader, mediaURL string) (*mediaFile, error) {
	tmpDir, err := os.MkdirTemp("", "sonicos-dl-*")
	if err != nil {
		return nil, err
	}

	var (
		path     string
		mimeType string
	)
	if strings.Contains(mediaURL, "googlevideo.com") || strings.Contains(mediaURL, "youtube.com") {
		path, mimeType, err = downloadWithYTDLP(ctx, tmpDir, mediaURL)
	} else {
		path, mimeType, err = downloadToFile(ctx, dl, tmpDir, mediaURL)
	}
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	mf, ferr := finalizeMedia(ctx, path, mimeType)
	if ferr != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, ferr
	}
	mf.cleanup = func() { _ = os.RemoveAll(tmpDir) }
	return mf, nil
}

// finalizeMedia probes path, normalizes video when necessary, and reads the
// final bytes into a mediaFile with accurate metadata.
func finalizeMedia(ctx context.Context, path, mimeType string) (*mediaFile, error) {
	return finalizeMediaChecked(ctx, path, mimeType, false)
}

func finalizeMediaChecked(ctx context.Context, path, mimeType string, requireVideo bool) (*mediaFile, error) {
	info, err := media.Probe(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("probe failed: %w", err)
	}
	if requireVideo && !info.HasVideo {
		return nil, fmt.Errorf("selected an audio-only stream for a video request")
	}

	if info.HasVideo {
		outPath := filepath.Join(filepath.Dir(path), "normalized.mp4")
		finalPath, changed, err := media.EnsureWhatsAppVideoWithInfo(ctx, path, outPath, info)
		if err != nil {
			return nil, fmt.Errorf("video normalize failed: %w", err)
		}
		path = finalPath
		mimeType = "video/mp4"
		if changed {
			if probed, perr := media.Probe(ctx, path); perr == nil {
				info = probed
			}
		}
	}

	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size == 0 {
		return nil, fmt.Errorf("downloaded file is empty")
	}
	if size > maxFileSize {
		return nil, fmt.Errorf("file too large (%s, max 2 GB)", formatSize(size))
	}

	var data []byte
	if size <= maxRAMReadSize {
		data, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
	}
	if mimeType == "" {
		mimeType = mimeFromInfo(info)
	}
	return &mediaFile{Data: data, Path: path, Size: size, MimeType: mimeType, Info: info}, nil
}

// downloadToFile streams a URL to a file inside dir, enforcing maxFileSize.
func downloadToFile(ctx context.Context, dl *downloader.Downloader, dir, mediaURL string) (string, string, error) {
	resp, err := dl.Client().Do(dl.NewRequest(ctx, "GET", mediaURL))
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("download failed with status: %d", resp.StatusCode)
	}

	ext := filepath.Ext(resp.Request.URL.Path)
	if ext == "" {
		ext = ".bin"
	}
	out, err := os.CreateTemp(dir, "media-*"+ext)
	if err != nil {
		return "", "", err
	}
	outPath := out.Name()

	limited := io.LimitReader(resp.Body, maxFileSize+1)
	written, err := io.Copy(out, limited)
	if err != nil {
		out.Close()
		return "", "", err
	}
	if err := out.Close(); err != nil {
		return "", "", err
	}
	if written > maxFileSize {
		return "", "", fmt.Errorf("file too large (%s)", formatSize(written))
	}

	mimeType := resp.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = mimeFromInfo(media.Info{HasVideo: strings.Contains(ext, "mp4") || strings.Contains(ext, "webm")})
	}
	return outPath, mimeType, nil
}

// downloadWithYTDLP downloads via yt-dlp into dir and returns the produced file.
func downloadWithYTDLP(ctx context.Context, dir, mediaURL string) (string, string, error) {
	outputTemplate := filepath.Join(dir, "%(title)s.%(ext)s")

	isAudio := strings.Contains(mediaURL, "audio") || strings.Contains(mediaURL, "m4a") || strings.Contains(mediaURL, "opus")

	dlCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()

	runAttempt := func(useFallbackVideo bool, includeCookies bool, ytClientProfile string) ([]byte, error) {
		clearDirEntries(dir)

		var ytArgs []string
		if isAudio {
			ytArgs = append([]string{}, audioFormatArgs()...)
		} else if useFallbackVideo {
			ytArgs = append(ytArgs, "-f", "bestvideo+bestaudio/best", "--merge-output-format", "mp4", "--postprocessor-args", "Merger+ffmpeg:-movflags +faststart")
		} else {
			ytArgs = append([]string{}, videoFormatArgs()...)
		}
		ytArgs = append(ytArgs,
			"-o", outputTemplate, "--no-playlist", "--no-warnings", "--ignore-errors",
			"--no-simulate",
		)
		ytArgs = append(ytArgs, potProviderArgs()...)
		if ytClientProfile != "" {
			ytArgs = append(ytArgs, "--extractor-args", "youtube:player_client="+ytClientProfile)
		}
		if includeCookies {
			ytArgs = append(ytArgs, cookieArgs()...)
		}
		ytArgs = append(ytArgs, proxyArgs(mediaURL)...)
		ytArgs = append(ytArgs, networkArgs()...)
		ytArgs = append(ytArgs, "--", mediaURL)

		cmd := exec.CommandContext(dlCtx, ytdlpBin, ytArgs...)
		cmd.Dir = dir
		return cmd.CombinedOutput()
	}

	output, err := runAttempt(false, true, "")
	if err != nil {
		if errors.Is(err, context.Canceled) || dlCtx.Err() != nil {
			return "", "", fmt.Errorf("yt-dlp failed: %v\n%s", err, string(output))
		}
		if isYouTubeURL(mediaURL) && isYouTubeRetryableOutput(string(output)) {
			for _, profile := range youtubeFallbackClientProfiles {
				if dlCtx.Err() != nil {
					break
				}
				useFallbackVideo := !isAudio && strings.Contains(string(output), "Requested format is not available")
				fbOut, fbErr := runAttempt(useFallbackVideo, false, profile)
				if fbErr == nil {
					output = fbOut
					err = nil
					break
				}
				output = fbOut
				err = fbErr
			}
		} else if !isAudio && strings.Contains(string(output), "Requested format is not available") {
			fbOut, fbErr := runAttempt(true, true, "")
			if fbErr != nil {
				return "", "", fmt.Errorf("yt-dlp fallback failed: %v\n%s", fbErr, string(fbOut))
			}
			output = fbOut
			err = nil
		}
	}
	if err != nil {
		return "", "", fmt.Errorf("yt-dlp failed: %v\n%s", err, string(output))
	}

	path, perr := firstFile(dir)
	if perr != nil {
		return "", "", perr
	}
	if rerr := rejectAudioOnly(ctx, path, !isAudio); rerr != nil {
		return "", "", rerr
	}
	mimeType := "video/mp4"
	if isAudio {
		mimeType = "audio/mpeg"
	}
	return path, mimeType, nil
}

func firstFile(dir string) (string, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("failed to read downloaded file: %w", err)
	}
	for _, f := range files {
		if !f.IsDir() {
			return filepath.Join(dir, f.Name()), nil
		}
	}
	return "", fmt.Errorf("no file downloaded")
}

func mimeFromInfo(info media.Info) string {
	if info.HasVideo {
		return "video/mp4"
	}
	if info.HasAudio {
		return "audio/mpeg"
	}
	return "image/jpeg"
}

func truncateOutput(s string) string {
	var nonEmpty []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, line)
		}
	}
	if len(nonEmpty) <= 6 {
		return strings.Join(nonEmpty, "\n")
	}
	return "... (truncated)\n" + strings.Join(nonEmpty[len(nonEmpty)-6:], "\n")
}

func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
