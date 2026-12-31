/*
File: record.go
Description: Records a call to a WAV file: the audio of the line and the audio of Asterisk, as two channels or mixed into one.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/liraRaphael/modem2sip-client/filter"
)

const (
	lineChannel   = 0 // audio of the line: the caller, when it is inbound
	remoteChannel = 1 // audio of Asterisk

	// recordQueue bounds the audio waiting to be written, per channel, so that a
	// direction which stops being read cannot grow without limit.
	recordQueue = filter.SampleRate // one second
	wavHeader   = 44
)

// recorder writes the two directions of a call. Each direction queues its
// samples, and every 20 ms a block of both is written, so they stay aligned in
// time even though they arrive at different moments.
type recorder struct {
	mu      sync.Mutex
	pending [2][]int16 // queued samples per channel, guarded by mu

	file   *os.File
	stereo bool
	frames int // samples written per channel
	err    error

	stop chan struct{}
	done chan struct{}
}

// newRecorder creates the WAV file at path, creating its directory, and starts
// writing. With stereo, the line is the left channel and Asterisk the right;
// otherwise both are mixed into one channel.
func newRecorder(path string, stereo bool) (*recorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create recording directory: %w", err)
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create recording: %w", err)
	}
	r := &recorder{file: file, stereo: stereo, stop: make(chan struct{}), done: make(chan struct{})}
	if _, err := file.Write(wavFile(r.channels(), 0)); err != nil {
		file.Close()
		return nil, fmt.Errorf("write recording header: %w", err)
	}
	go r.run()
	return r, nil
}

// channels returns the number of channels of the file.
func (r *recorder) channels() int {
	if r.stereo {
		return 2
	}
	return 1
}

// run writes a block every frame until Close is called.
func (r *recorder) run() {
	defer close(r.done)
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			r.flush(frameSamples)
		}
	}
}

// writeLine queues audio of the line, as PCM16 bytes. It never blocks, so it
// can be used as the writer of a TeeReader.
func (r *recorder) writeLine(p []byte) (int, error) {
	r.push(lineChannel, toSamples(p))
	return len(p), nil
}

// writeRemote queues audio of Asterisk.
func (r *recorder) writeRemote(samples []int16) {
	r.push(remoteChannel, samples)
}

// push adds samples to a channel, dropping the oldest beyond recordQueue.
func (r *recorder) push(channel int, samples []int16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	queue := append(r.pending[channel], samples...)
	if extra := len(queue) - recordQueue; extra > 0 {
		queue = queue[extra:]
	}
	r.pending[channel] = queue
}

// flush writes up to n samples of each channel. A channel with less audio is
// padded with silence. It must not run concurrently with itself.
func (r *recorder) flush(n int) {
	var block [2][]int16
	r.mu.Lock()
	for channel := range r.pending {
		take := min(n, len(r.pending[channel]))
		block[channel] = make([]int16, n)
		copy(block[channel], r.pending[channel][:take])
		r.pending[channel] = r.pending[channel][take:]
	}
	r.mu.Unlock()

	if r.err != nil {
		return
	}
	out := make([]byte, 0, n*r.channels()*2)
	for i := range n {
		if r.stereo {
			out = binary.LittleEndian.AppendUint16(out, uint16(block[lineChannel][i]))
			out = binary.LittleEndian.AppendUint16(out, uint16(block[remoteChannel][i]))
		} else {
			// Mixing halves each voice, so that the sum cannot clip.
			mixed := (int32(block[lineChannel][i]) + int32(block[remoteChannel][i])) / 2
			out = binary.LittleEndian.AppendUint16(out, uint16(int16(mixed)))
		}
	}
	if _, err := r.file.Write(out); err != nil {
		r.err = fmt.Errorf("write recording: %w", err)
		return
	}
	r.frames += n
}

// hasPending reports whether any channel still has audio queued.
func (r *recorder) hasPending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending[lineChannel]) > 0 || len(r.pending[remoteChannel]) > 0
}

// Close writes the audio still queued, fixes the sizes in the WAV header and
// closes the file. It is not safe to call twice.
func (r *recorder) Close() error {
	close(r.stop)
	<-r.done
	for r.hasPending() {
		r.flush(frameSamples)
	}
	if r.err == nil {
		_, err := r.file.WriteAt(wavFile(r.channels(), r.frames), 0)
		if err != nil {
			r.err = fmt.Errorf("finish recording header: %w", err)
		}
	}
	return errors.Join(r.err, r.file.Close())
}

// wavFile returns the header of a 16-bit PCM WAV file at the call sample rate,
// with the size of frames samples per channel.
func wavFile(channels, frames int) []byte {
	dataBytes := uint32(frames * channels * 2)
	header := make([]byte, 0, wavHeader)
	header = append(header, "RIFF"...)
	header = binary.LittleEndian.AppendUint32(header, 36+dataBytes)
	header = append(header, "WAVE"...)
	header = append(header, "fmt "...)
	header = binary.LittleEndian.AppendUint32(header, 16)
	header = binary.LittleEndian.AppendUint16(header, 1) // PCM
	header = binary.LittleEndian.AppendUint16(header, uint16(channels))
	header = binary.LittleEndian.AppendUint32(header, filter.SampleRate)
	header = binary.LittleEndian.AppendUint32(header, filter.SampleRate*uint32(channels)*2)
	header = binary.LittleEndian.AppendUint16(header, uint16(channels*2))
	header = binary.LittleEndian.AppendUint16(header, 16)
	header = append(header, "data"...)
	return binary.LittleEndian.AppendUint32(header, dataBytes)
}

// recordingName returns the file name of a call started at start:
// AAAAMMDD-HHMMSS_origin_to_destination.wav.
func recordingName(start time.Time, origin, destination string) string {
	return start.Format("20060102-150405") + "_" + safeName(origin) + "_to_" + safeName(destination) + ".wav"
}

// safeName keeps the characters that are safe in a file name and replaces the
// others with "_". An empty name becomes "unknown".
func safeName(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '+', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
