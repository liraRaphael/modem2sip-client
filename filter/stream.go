package filter

import (
	"encoding/binary"
	"io"
)

// Format is how samples are encoded in a stream.
type Format int

const (
	PCM16 Format = iota // signed 16-bit, little endian
	PCMU8               // unsigned 8-bit
)

func (f Format) size() int {
	if f == PCMU8 {
		return 1
	}
	return 2
}

type reader struct {
	src     io.Reader
	format  Format
	filter  Filter
	buf     []byte
	partial int    // bytes at the start of buf that do not form a sample yet
	pending []byte // filtered and not yet returned
	err     error
}

// NewReader filters the audio read from src. It returns as soon as src does, so
// the size of the chunks, and therefore the latency, is set by the source.
func NewReader(src io.Reader, format Format, f Filter) io.Reader {
	// 20 ms at a time.
	return &reader{src: src, format: format, filter: f, buf: make([]byte, SampleRate/50*format.size())}
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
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

	out := make([]byte, len(frame)*size)
	for i, s := range frame {
		if r.format == PCMU8 {
			out[i] = byte(min((int(s)+128)>>8, 127) + 128)
		} else {
			binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
		}
	}
	r.pending = out
	r.partial = copy(r.buf, r.buf[len(frame)*size:n])
}
