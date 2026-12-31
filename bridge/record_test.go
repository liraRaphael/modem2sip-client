/*
File: record_test.go
Description: Tests of the call recorder: WAV header and sizes, the two channels or the mix, and the file names.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readWAV returns the channels, sample rate and PCM16 samples of a WAV file.
func readWAV(t *testing.T, path string) (channels int, rate uint32, samples []int16) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < wavHeader || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" || string(data[36:40]) != "data" {
		t.Fatalf("not a WAV file: % x", data[:min(len(data), wavHeader)])
	}
	if size := binary.LittleEndian.Uint32(data[4:8]); int(size) != len(data)-8 {
		t.Errorf("RIFF size %d, file has %d bytes after it", size, len(data)-8)
	}
	channels = int(binary.LittleEndian.Uint16(data[22:24]))
	rate = binary.LittleEndian.Uint32(data[24:28])
	dataBytes := int(binary.LittleEndian.Uint32(data[40:44]))
	if dataBytes != len(data)-wavHeader {
		t.Errorf("data size %d, file has %d bytes of data", dataBytes, len(data)-wavHeader)
	}
	for i := wavHeader; i+1 < len(data); i += 2 {
		samples = append(samples, int16(binary.LittleEndian.Uint16(data[i:])))
	}
	return channels, rate, samples
}

// sums returns the sum of the samples of each channel of an interleaved stream.
func sums(samples []int16, channels int) []int64 {
	out := make([]int64, channels)
	for i, s := range samples {
		out[i%channels] += int64(s)
	}
	return out
}

func TestRecorderStereoKeepsDirectionsApart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "call.wav")
	rec, err := newRecorder(path, true)
	if err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 0, 2*320)
	for range 320 {
		line = binary.LittleEndian.AppendUint16(line, uint16(int16(1000)))
	}
	rec.writeLine(line)
	remote := make([]int16, 160)
	for i := range remote {
		remote[i] = -2000
	}
	rec.writeRemote(remote)
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}

	channels, rate, samples := readWAV(t, path)
	if channels != 2 || rate != 8000 {
		t.Fatalf("channels %d at %d Hz, want 2 at 8000", channels, rate)
	}
	if len(samples) != 320*2 {
		t.Fatalf("%d samples, want 640 (320 frames of 2 channels)", len(samples))
	}
	got := sums(samples, 2)
	if got[0] != 320*1000 || got[1] != 160*-2000 {
		t.Errorf("sums per channel %v, want [320000 -320000]", got)
	}
}

func TestRecorderMonoMixes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mono.wav")
	rec, err := newRecorder(path, false)
	if err != nil {
		t.Fatal(err)
	}
	rec.writeRemote([]int16{1000, 1000, 1000, 1000})
	quiet := int16(-1000)
	rec.writeLine(binary.LittleEndian.AppendUint16(nil, uint16(quiet)))
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}

	channels, _, samples := readWAV(t, path)
	if channels != 1 {
		t.Fatalf("channels %d, want 1", channels)
	}
	if len(samples) != 160 {
		t.Fatalf("%d samples, want one block of 160", len(samples))
	}
	// The line is silent after its single sample; the mix halves each voice.
	if samples[0] != 0 || samples[1] != 500 {
		t.Errorf("mixed samples %d, %d; want 0, 500", samples[0], samples[1])
	}
}

func TestRecorderEmptyCallHasOnlySilence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.wav")
	rec, err := newRecorder(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	channels, _, samples := readWAV(t, path)
	if channels != 2 || len(samples) != 0 {
		t.Errorf("channels %d with %d samples, want 2 channels and no samples", channels, len(samples))
	}
}

func TestRecorderQueueIsBounded(t *testing.T) {
	rec := &recorder{}
	rec.pending = [2][]int16{}
	rec.push(remoteChannel, make([]int16, recordQueue+500))
	if got := len(rec.pending[remoteChannel]); got != recordQueue {
		t.Errorf("queued %d samples, want at most %d", got, recordQueue)
	}
}

func TestRecordingName(t *testing.T) {
	start := time.Date(2026, time.December, 31, 23, 59, 58, 0, time.UTC)
	tests := []struct{ origin, destination, want string }{
		{"+5511999990000", "1001", "20261231-235958_+5511999990000_to_1001.wav"},
		{"", "s", "20261231-235958_unknown_to_s.wav"},
		{"11 9/9", "../x", "20261231-235958_11_9_9_to____x.wav"},
	}
	for _, test := range tests {
		if got := recordingName(start, test.origin, test.destination); got != test.want {
			t.Errorf("recordingName(%q, %q) = %q, want %q", test.origin, test.destination, got, test.want)
		}
	}
}
