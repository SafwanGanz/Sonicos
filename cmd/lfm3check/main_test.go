package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestParsePCM16WAV(t *testing.T) {
	input := testWAV(16000, 1, 16, 1, []byte{1, 0, 2, 0})
	got, err := parsePCM16WAV(input)
	if err != nil || len(got) != 4 || got[0] != 1 || got[2] != 2 {
		t.Fatalf("PCM = %v, err=%v", got, err)
	}
	if _, err := parsePCM16WAV(testWAV(24000, 1, 16, 1, []byte{1, 0})); err == nil {
		t.Fatal("expected wrong sample rate to fail")
	}
}

func TestWAVWriterProducesValidPCM16File(t *testing.T) {
	path := filepath.Join(t.TempDir(), "response.wav")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := newWAVWriter(file, 24000)
	if err != nil {
		t.Fatal(err)
	}
	pcm := []byte{0x10, 0x20, 0x30, 0x40}
	if err := writer.WritePCM(pcm); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 44+len(pcm) || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" || string(data[36:40]) != "data" {
		t.Fatalf("invalid WAV header or length: %x", data[:min(len(data), 44)])
	}
	if rate := binary.LittleEndian.Uint32(data[24:28]); rate != 24000 {
		t.Fatalf("sample rate = %d, want 24000", rate)
	}
	if size := binary.LittleEndian.Uint32(data[40:44]); size != uint32(len(pcm)) {
		t.Fatalf("data size = %d, want %d", size, len(pcm))
	}
}

func testWAV(rate uint32, channels, bits, format uint16, pcm []byte) []byte {
	data := make([]byte, 44+len(pcm))
	copy(data[:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], format)
	binary.LittleEndian.PutUint16(data[22:24], channels)
	binary.LittleEndian.PutUint32(data[24:28], rate)
	binary.LittleEndian.PutUint32(data[28:32], rate*uint32(channels)*uint32(bits/8))
	binary.LittleEndian.PutUint16(data[32:34], channels*(bits/8))
	binary.LittleEndian.PutUint16(data[34:36], bits)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(len(pcm)))
	copy(data[44:], pcm)
	return data
}
