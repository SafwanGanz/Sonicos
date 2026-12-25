// lfm3check sends one PCM16 WAV utterance through llama.cpp's native audio
// realtime conversation API and writes the model's native audio response.
package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/streaming/lfm3"
)

func main() {
	inputPath := flag.String("input", "", "16 kHz mono PCM16 WAV input file")
	outputPath := flag.String("output", "lfm3-response.wav", "output WAV path")
	timeout := flag.Duration("timeout", 2*time.Minute, "maximum time to connect and receive a response")
	flag.Parse()
	if strings.TrimSpace(*inputPath) == "" {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/lfm3check -input speech.wav [-output response.wav]")
		os.Exit(2)
	}
	if err := run(*inputPath, *outputPath, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "LFM3 speech test failed:", err)
		os.Exit(1)
	}
}

func run(inputPath, outputPath string, timeout time.Duration) error {
	input, err := os.ReadFile(inputPath)
	if err != nil {
		return fmt.Errorf("read input WAV: %w", err)
	}
	pcm, err := parsePCM16WAV(input)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	session, err := lfm3.Dial(ctx, lfm3.Config{
		BaseURL:      strings.TrimSpace(os.Getenv("LFM3_BASE_URL")),
		Model:        strings.TrimSpace(os.Getenv("LFM3_MODEL")),
		Instructions: "You are Sonicos, a helpful voice assistant. Answer the spoken question briefly and naturally.",
	})
	if err != nil {
		return fmt.Errorf("connect/configure realtime session: %w", err)
	}
	defer session.Close()
	fmt.Printf("Connected; input rate %d Hz, output rate %d Hz. Sending %d bytes of native PCM audio.\n", session.InputRate, session.OutputRate, len(pcm))
	const chunkSize = 1920 // 60 ms of mono PCM16 at 16 kHz.
	for offset := 0; offset < len(pcm); offset += chunkSize {
		end := min(offset+chunkSize, len(pcm))
		if err := session.AppendAudio(ctx, pcm[offset:end]); err != nil {
			return err
		}
	}
	if err := session.CompleteTurn(ctx); err != nil {
		return err
	}
	file, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create output WAV: %w", err)
	}
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(outputPath)
		}
	}()
	writer, err := newWAVWriter(file, session.OutputRate)
	if err != nil {
		return err
	}
	var responseText strings.Builder
	var audioBytes int64
	for {
		event, err := session.Read(ctx)
		if err != nil {
			return fmt.Errorf("read realtime response: %w", err)
		}
		switch event.Type {
		case "response.output_text.delta":
			responseText.WriteString(event.Delta)
		case "response.output_audio.delta":
			chunk, err := decodeAudioDelta(event.Delta)
			if err != nil {
				return err
			}
			if err := writer.WritePCM(chunk); err != nil {
				return err
			}
			audioBytes += int64(len(chunk))
		case "response.done":
			if audioBytes == 0 {
				return errors.New("server completed without audio output")
			}
			if err := writer.Close(); err != nil {
				return err
			}
			ok = true
			if text := strings.TrimSpace(responseText.String()); text != "" {
				fmt.Println("Response text:", text)
			}
			fmt.Printf("Wrote %d bytes of audio to %s (%d Hz mono PCM16).\n", audioBytes, outputPath, session.OutputRate)
			return nil
		}
	}
}

func parsePCM16WAV(data []byte) ([]byte, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, errors.New("input must be a valid RIFF/WAVE file")
	}
	var rate uint32
	var channels, bits, format uint16
	var pcm []byte
	for offset := 12; offset+8 <= len(data); {
		id := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		start, end := offset+8, offset+8+size
		if size < 0 || end > len(data) {
			return nil, errors.New("input WAV contains an invalid chunk size")
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, errors.New("input WAV fmt chunk is too short")
			}
			format = binary.LittleEndian.Uint16(data[start : start+2])
			channels = binary.LittleEndian.Uint16(data[start+2 : start+4])
			rate = binary.LittleEndian.Uint32(data[start+4 : start+8])
			bits = binary.LittleEndian.Uint16(data[start+14 : start+16])
		case "data":
			pcm = data[start:end]
		}
		offset = end + (size & 1)
	}
	if format != 1 || channels != 1 || rate != 16000 || bits != 16 {
		return nil, fmt.Errorf("input WAV must be PCM16 mono at 16000 Hz (got format=%d channels=%d rate=%d bits=%d)", format, channels, rate, bits)
	}
	if len(pcm) == 0 || len(pcm)%2 != 0 {
		return nil, errors.New("input WAV has no valid PCM16 audio data")
	}
	return pcm, nil
}

func decodeAudioDelta(encoded string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(encoded)
}

func newWAVWriter(w io.WriteSeeker, sampleRate int) (*wavWriter, error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, fmt.Errorf("invalid output sample rate %d", sampleRate)
	}
	writer := &wavWriter{w: w, sampleRate: uint32(sampleRate)}
	if _, err := w.Write(make([]byte, 44)); err != nil {
		return nil, err
	}
	return writer, nil
}

type wavWriter struct {
	w          io.WriteSeeker
	sampleRate uint32
	dataBytes  uint32
}

func (w *wavWriter) WritePCM(pcm []byte) error {
	if len(pcm)%2 != 0 {
		return errors.New("server returned an odd-length PCM16 audio delta")
	}
	n, err := w.w.Write(pcm)
	w.dataBytes += uint32(n)
	if err == nil && n != len(pcm) {
		return io.ErrShortWrite
	}
	return err
}

func (w *wavWriter) Close() error {
	if _, err := w.w.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var header [44]byte
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], 36+w.dataBytes)
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], 1)
	binary.LittleEndian.PutUint32(header[24:28], w.sampleRate)
	binary.LittleEndian.PutUint32(header[28:32], w.sampleRate*2)
	binary.LittleEndian.PutUint16(header[32:34], 2)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], w.dataBytes)
	if _, err := w.w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.w.Seek(0, io.SeekEnd)
	return err
}
