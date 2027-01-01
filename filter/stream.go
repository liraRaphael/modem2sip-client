/*
File: stream.go
Description: Applies filters to io.Reader audio streams, converting between the stream encoding and 16-bit samples.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"encoding/binary"
	"io"
	"time"
)

// Format is how samples are encoded in a stream.
type Format int

const (
	PCM16 Format = iota // signed 16-bit, little endian
	PCMU8               // unsigned 8-bit
	// PCMS8 is signed 8-bit. Only the bridge reads or writes it, converting to
	// PCM16 first: the filters always get PCM16.
	PCMS8
)

// size is the number of bytes of one sample.
func (f Format) size() int {
	if f == PCMU8 || f == PCMS8 {
		return 1
	}
	return 2
}

// reader is an io.Reader that filters the audio of another one.
type reader struct {
	src     io.Reader
	format  Format
	filter  Filter
	buf     []byte
	partial int    // bytes at the start of buf that do not form a sample yet
	pending []byte // filtered and not yet returned
	err     error
	flushed bool
}

// NewReader filters the audio read from src. It returns as soon as src does, so
// the size of the chunks, and therefore the latency, is set by the source.
func NewReader(src io.Reader, format Format, f Filter) io.Reader {
	return newReader(src, format, f, 0)
}

// newReader reads at most frame of audio at a time, 20 ms when not positive.
func newReader(src io.Reader, format Format, f Filter, frame time.Duration) io.Reader {
	if frame <= 0 {
		frame = 20 * time.Millisecond
	}
	size := max(1, samples(frame)) * format.size()
	return &reader{src: src, format: format, filter: f, buf: make([]byte, size)}
}

// Read returns filtered audio. At the end of the source it first returns what the filters held
// back, then the source error.
func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if r.err == io.EOF && !r.flushed {
			r.flush()
			continue
		}
		if r.err != nil {
			return 0, r.err
		}
		n, err := r.src.Read(r.buf[r.partial:])
		r.err = err
		r.process(r.partial + n)
		if n == 0 && err == nil {
			return 0, nil
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// flush pushes silence through the filters, to get the audio they hold back.
func (r *reader) flush() {
	r.flushed = true
	held, ok := r.filter.(flusher)
	if !ok || held.latency() == 0 {
		return
	}
	frame := make([]int16, held.latency())
	r.filter.Process(frame)
	r.pending = r.encode(frame)
}

// encode converts samples to bytes in the format of the stream.
func (r *reader) encode(frame []int16) []byte {
	out := make([]byte, len(frame)*r.format.size())
	for i, s := range frame {
		if r.format == PCMU8 {
			out[i] = byte(min((int(s)+128)>>8, 127) + 128)
		} else {
			binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
		}
	}
	return out
}

// process filters the whole samples among the first n bytes of buf.
func (r *reader) process(n int) {
	size := r.format.size()
	frame := make([]int16, n/size)
	for i := range frame {
		if r.format == PCMU8 {
			frame[i] = int16(int(r.buf[i])-128) << 8
		} else {
			frame[i] = int16(binary.LittleEndian.Uint16(r.buf[2*i:]))
		}
	}

	r.filter.Process(frame)

	r.pending = r.encode(frame)
	r.partial = copy(r.buf, r.buf[len(frame)*size:n])
}
