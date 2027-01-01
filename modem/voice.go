/*
File: voice.go
Description: Implements voice mode: starting and leaving a voice stream, DLE shielding of
the audio and decoding of the events the modem reports during a call.
Authors: liraRaphael and Claude (AI)
*/

package modem

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Voice data is "DLE shielded" (V.253): DLE introduces a code, and a DLE in the
// audio is doubled.
const (
	dle = 0x10
	etx = 0x03
	sub = 0x1A
)

// VoiceEventType is something the modem detected while carrying voice.
type VoiceEventType string

const (
	VoiceDTMF      VoiceEventType = "DTMF"
	VoiceBusy      VoiceEventType = "BUSY"
	VoiceDialTone  VoiceEventType = "DIAL_TONE"
	VoiceSilence   VoiceEventType = "SILENCE" // "presumed hangup" timeout
	VoiceQuiet     VoiceEventType = "QUIET"   // "presumed end of message"
	VoiceLoopBreak VoiceEventType = "LOOP_INTERRUPTION"
	VoiceRing      VoiceEventType = "RING"
	// VoiceUnderrun means the modem ran out of audio to send to the line, so the
	// last block should be sent again.
	VoiceUnderrun VoiceEventType = "UNDERRUN"
	VoiceOther    VoiceEventType = "OTHER"
)

// VoiceEvent is a DLE code received while carrying voice.
type VoiceEvent struct {
	Type  VoiceEventType
	Digit byte // VoiceDTMF only
	Code  byte // the byte after DLE
}

// VoiceStream carries the audio of the line, in the format chosen with AT+VSM.
// Read returns io.EOF once the modem ends the stream.
type VoiceStream interface {
	io.ReadWriteCloser
	// Events is never closed: stop reading it when Read ends.
	Events() <-chan VoiceEvent
}

const (
	voiceReceive  = "+VRX"
	voiceTransmit = "+VTX"
	voiceDuplex   = "+VTR"

	// audioChunks bounds the audio kept while nobody reads.
	audioChunks = 256
	statsEvery  = 5 * time.Second
)

// voiceStream is the VoiceStream of a connection.
type voiceStream struct {
	c      *connection
	mode   string
	audio  chan []byte
	events chan VoiceEvent
	done   chan struct{}
	once   sync.Once
	close  sync.Once

	// Owned by the read loop, under c.mu.
	escaped  bool
	shielded bool // between "DLE /" and "DLE ~"
	reported bool // the key of this bracket was already delivered
	skipLF   bool
	ended    bool
	rxBytes  int
	rxLevel  audioLevel // levels since the last statistics line
	dropped  int
	lastLog  time.Time

	pending []byte // read side

	txMu    sync.Mutex
	txBytes int
}

// receiving reports whether the modem sends audio in this mode.
func (v *voiceStream) receiving() bool { return v.mode != voiceTransmit }

// transmitting reports whether the stream is transmit only.
func (v *voiceStream) transmitting() bool { return v.mode == voiceTransmit }

// StartVoice sends a voice command and returns the stream once the modem
// answers CONNECT.
func (c *connection) StartVoice(ctx context.Context, cmd []byte) (VoiceStream, error) {
	command := string(cmd)
	upper := strings.ToUpper(command)
	var mode string
	for _, m := range []string{voiceReceive, voiceTransmit, voiceDuplex} {
		if strings.HasSuffix(upper, m) {
			mode = m
		}
	}
	if mode == "" {
		return nil, fmt.Errorf("not a voice command: %q", command)
	}
	if err := c.acquire(); err != nil {
		return nil, err
	}
	defer c.cmdMu.Unlock()

	v := &voiceStream{
		c: c, mode: mode, lastLog: time.Now(),
		audio:  make(chan []byte, audioChunks),
		events: make(chan VoiceEvent, 64),
		done:   make(chan struct{}),
	}
	p := &pending{command: command, done: make(chan result, 1), start: v}
	done := p.done
	c.setPending(p)
	defer c.setPending(nil)

	if err := c.send(command, []byte(command+"\r")); err != nil {
		return nil, fmt.Errorf("write %q: %w", command, err)
	}
	select {
	case r := <-done:
		if !strings.Contains(r.text, "CONNECT") {
			return nil, fmt.Errorf("%s: modem answered %q", command, r.text)
		}
		c.log.Info("voice stream started", zap.String("command", command))
		return v, nil
	case <-ctx.Done():
		c.dirty = true
		return nil, ctx.Err()
	case <-c.done:
		return nil, ErrClosed
	case <-time.After(c.options.CommandTimeout):
		c.dirty = true
		return nil, fmt.Errorf("%s: %w", command, ErrTimeout)
	}
}

// decode handles received data until the stream ends and returns how many
// bytes it used.
func (v *voiceStream) decode(data []byte) int {
	audio := make([]byte, 0, len(data))
	used := 0
	for _, b := range data {
		used++
		if v.escaped {
			v.escaped = false
			switch b {
			case dle:
				audio = append(audio, dle)
			case sub:
				audio = append(audio, dle, dle)
			case etx:
				v.push(audio)
				v.c.log.Info("voice stream ended",
					zap.String("reason", "DLE ETX"),
					zap.String("mode", v.mode),
					zap.Int("rx_bytes", v.rxBytes))
				v.finish()
				return used
			default:
				v.code(b)
			}
			continue
		}
		if b == dle {
			v.escaped = true
			continue
		}
		audio = append(audio, b)
	}
	v.push(audio)
	return used
}

// decodeCode takes the DLE codes sent while transmitting. It reports whether
// the byte was part of one.
func (v *voiceStream) decodeCode(b byte) bool {
	switch {
	case v.escaped:
		v.escaped = false
		v.code(b)
		return true
	case b == dle:
		v.escaped = true
		return true
	}
	return false
}

// audioLevel summarizes raw 8-bit audio samples: their minimum, maximum and mean.
// Silence on a line coded as unsigned 8-bit PCM stays near 128; a line with no
// signal shows a range of almost zero around it.
type audioLevel struct {
	min, max byte
	sum, n   uint64
}

// add records the samples of p.
func (l *audioLevel) add(p []byte) {
	for _, b := range p {
		if l.n == 0 || b < l.min {
			l.min = b
		}
		if l.n == 0 || b > l.max {
			l.max = b
		}
		l.sum += uint64(b)
		l.n++
	}
}

// mean returns the average sample, or 0 when no sample was recorded.
func (l audioLevel) mean() float64 {
	if l.n == 0 {
		return 0
	}
	return float64(l.sum) / float64(l.n)
}

// push queues received audio, dropping the oldest chunk when full. It also
// records the audio levels reported by the statistics line.
func (v *voiceStream) push(audio []byte) {
	if len(audio) == 0 {
		return
	}
	v.rxBytes += len(audio)
	v.rxLevel.add(audio)
	for {
		select {
		case v.audio <- audio:
			if time.Since(v.lastLog) >= statsEvery {
				v.lastLog = time.Now()
				v.c.log.Debug("voice receive statistics",
					zap.Int("rx_bytes", v.rxBytes),
					zap.Int("dropped_chunks", v.dropped),
					zap.Uint8("rx_min", v.rxLevel.min),
					zap.Uint8("rx_max", v.rxLevel.max),
					zap.Float64("rx_mean", v.rxLevel.mean()))
				v.rxLevel = audioLevel{}
			}
			return
		default:
		}
		select {
		case <-v.audio: // drop the oldest, to bound latency
			v.dropped++
		default:
		}
	}
}

// code turns a DLE code of the CX930xx (table 5-2) into an event.
func (v *voiceStream) code(b byte) {
	event := VoiceEvent{Type: VoiceOther, Code: b}
	switch {
	case b == '/':
		v.shielded, v.reported = true, false
		return
	case b == '~':
		v.shielded = false
		return
	case strings.IndexByte("0123456789*#ABCD", b) >= 0:
		// Inside a bracket the modem repeats the key while it is pressed.
		if v.shielded && v.reported {
			return
		}
		v.reported = true
		event.Type, event.Digit = VoiceDTMF, b
	case b == 'b':
		event.Type = VoiceBusy
	case b == 'd':
		event.Type = VoiceDialTone
	case b == 's':
		event.Type = VoiceSilence
	case b == 'q':
		event.Type = VoiceQuiet
	case b == 'l':
		event.Type = VoiceLoopBreak
	case b == 'R':
		event.Type = VoiceRing
	case b == 'u':
		event.Type = VoiceUnderrun
	}
	v.c.log.Debug("modem voice event received",
		zap.String("entity", "voice_stream"),
		zap.String("event_type", string(event.Type)),
		zap.String("raw_code", string(rune(b))),
		zap.Uint8("raw_byte", b))
	select {
	case v.events <- event:
	default:
		v.c.log.Warn("modem voice event dropped",
			zap.String("entity", "voice_stream"),
			zap.String("event_type", string(event.Type)))
	}
}

// finish marks the stream as ended. It is safe to call more than once.
func (v *voiceStream) finish() {
	v.once.Do(func() {
		v.ended = true
		close(v.done)
	})
}

// Events returns the channel of voice events, which is never closed.
func (v *voiceStream) Events() <-chan VoiceEvent { return v.events }

// Read returns received audio, blocking until some arrives. It returns io.EOF
// after the stream ends and the queued audio is consumed.
func (v *voiceStream) Read(p []byte) (int, error) {
	if len(v.pending) == 0 {
		select {
		case v.pending = <-v.audio:
		case <-v.done:
			select {
			case v.pending = <-v.audio:
			default:
				return 0, io.EOF
			}
		}
	}
	n := copy(p, v.pending)
	v.pending = v.pending[n:]
	return n, nil
}

// Write sends audio to the line. It fails in a receive only stream.
func (v *voiceStream) Write(p []byte) (int, error) {
	if v.mode == voiceReceive {
		return 0, fmt.Errorf("modem: cannot write to a %s stream", voiceReceive)
	}
	v.txMu.Lock()
	defer v.txMu.Unlock()

	select {
	case <-v.done:
		return 0, io.ErrClosedPipe
	default:
	}
	out := make([]byte, 0, len(p))
	for _, b := range p {
		if b == dle {
			out = append(out, dle)
		}
		out = append(out, b)
	}
	if err := v.c.write(out); err != nil {
		return 0, fmt.Errorf("modem: write voice: %w", err)
	}
	v.txBytes += len(p)
	return len(p), nil
}

// Close leaves the voice data state and waits for the modem to confirm.
func (v *voiceStream) Close() error {
	var err error
	v.close.Do(func() { err = v.leave() })
	return err
}

// leave sends the DLE code that ends the current voice mode and waits for the
// modem to answer.
func (v *voiceStream) leave() error {
	c := v.c
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()

	// DTE codes of table 5-3, plus "DLE ^" to leave voice duplex.
	end := map[string]byte{voiceReceive: '!', voiceTransmit: etx, voiceDuplex: '^'}[v.mode]

	p := &pending{command: v.mode, done: make(chan result, 1)}
	done := p.done

	// Wait for a write in progress, so the code is not mixed with audio.
	v.txMu.Lock()
	defer v.txMu.Unlock()

	c.mu.Lock()
	if v.ended || c.closed() {
		c.mu.Unlock()
		v.finish()
		return nil
	}
	c.pending = p
	c.mu.Unlock()
	defer c.setPending(nil)
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		v.finish()
		if c.voice == v {
			c.voice = nil
		}
		c.log.Debug("voice stream closed",
			zap.String("reason", "local voice stream close"),
			zap.String("mode", v.mode),
			zap.String("raw_mode", v.mode),
			zap.Int("rx_bytes", v.rxBytes),
			zap.Int("tx_bytes", v.txBytes), zap.Int("dropped_chunks", v.dropped))
	}()

	if err := c.send(v.mode, []byte{dle, end}); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-c.done:
		return ErrClosed
	case <-time.After(c.options.CommandTimeout):
		c.dirty = true
		return fmt.Errorf("modem: leave voice mode: %w", ErrTimeout)
	}
}
