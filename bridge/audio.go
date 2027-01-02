/*
File: audio.go
Description: Audio path of a call: moves sound between the modem voice stream and the SIP call, including format conversion, half duplex switching and DTMF.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"path/filepath"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

const (
	// frameBytes is 20 ms of PCM16 at 8 kHz.
	frameBytes = 320
	tonePause  = 50 * time.Millisecond
)

// audio carries the sound of a call between the modem and SIP.
type audio struct {
	s        *session
	call     sip.Call
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	ended    chan string // why the line side ended
	endOnce  sync.Once
	keys     chan byte     // pressed on the line, to send to Asterisk
	underrun chan struct{} // the modem ran out of audio to send
	rec      *recorder     // nil when the call is not recorded
	closeRec sync.Once
	busy     busyCounter // the <DLE>b reports of the line
}

// busyCounter counts the busy reports of the line that fall inside a window, so
// that one false report does not end a call.
type busyCounter struct {
	mu    sync.Mutex
	times []time.Time
}

// hit records a busy report at now and returns how many reports are inside the
// window ending at now. Reports older than window are forgotten.
func (b *busyCounter) hit(now time.Time, window time.Duration) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.times[:0]
	for _, t := range b.times {
		if now.Sub(t) <= window {
			kept = append(kept, t)
		}
	}
	b.times = append(kept, now)
	return len(b.times)
}

// writerFunc adapts a function to io.Writer.
type writerFunc func(p []byte) (int, error)

// Write implements io.Writer.
func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// end reports why the line side ended. It does not block; only the first pending reason is kept.
func (a *audio) end(reason string) {
	a.endOnce.Do(func() {
		a.s.log.Info("line audio ended",
			zap.String("reason", reason),
			zap.String("number", a.call.Number()),
			zap.String("raw_reason", reason))
		select {
		case a.ended <- reason:
		default:
		}
	})
}

// stop may be called more than once. In full duplex the SIP call must have
// ended, or the context canceled, for the goroutines to finish. The recording,
// if any, is closed once they have finished writing to it.
func (a *audio) stop() {
	a.cancel()
	a.wg.Wait()
	a.closeRec.Do(func() {
		if a.rec == nil {
			return
		}
		if err := a.rec.Close(); err != nil {
			a.s.log.Error("failed to close call recording", zap.Error(err),
				zap.String("entity", "call_recording"))
		}
	})
}

// startRecording opens the WAV file of the call. A failure is logged and the
// call goes on without a recording.
func (s *session) startRecording() *recorder {
	start := time.Now()
	path := filepath.Join(s.config.RecordPath, recordingName(start, s.origin, s.destination))
	rec, err := newRecorder(path, s.config.RecordStereo)
	if err != nil {
		s.log.Error("failed to start call recording", zap.Error(err),
			zap.String("entity", "call_recording"))
		return nil
	}
	s.log.Info("call recording started", zap.String("entity", "call_recording"),
		zap.Bool("stereo", s.config.RecordStereo))
	return rec
}

// startAudio puts the modem in voice data mode and joins both sides. Each
// direction is measured before and after its filters (see levelMeter), so the
// debug log shows where the audio level drops.
func (s *session) startAudio(ctx context.Context, call sip.Call) (*audio, error) {
	ctx, cancel := context.WithCancel(ctx)
	a := &audio{
		s: s, call: call, ctx: ctx, cancel: cancel,
		ended:    make(chan string, 1),
		keys:     make(chan byte, 32),
		underrun: make(chan struct{}, 1),
	}
	if s.config.Recording {
		a.rec = s.startRecording()
	}

	open := s.line.Duplex
	if s.config.HalfDuplex {
		open = s.line.Receive
	}
	stream, err := open(ctx)
	if err != nil {
		cancel()
		a.stop()
		return nil, err
	}

	filters := s.newFilter()
	fromLine, toFilter := io.Pipe()
	a.wg.Go(func() { a.sendKeys() })
	a.wg.Go(func() {
		// Line to Asterisk.
		decoded := newLevelMeter(&decoder{src: fromLine, format: s.config.Format}, "line_raw", s.log)
		var source io.Reader = newLevelMeter(filters.Receive(decoded), "line_filtered", s.log)
		if a.rec != nil {
			source = io.TeeReader(source, writerFunc(a.rec.writeLine))
		}
		buf := make([]byte, frameBytes)
		var writeFailed sync.Once
		for {
			n, err := source.Read(buf)
			if n > 0 {
				if _, writeErr := call.Write(buf[:n]); writeErr != nil {
					if errors.Is(writeErr, sip.ErrCallEnded) {
						break
					}
					writeFailed.Do(func() {
						s.log.Debug("audio to Asterisk write failed",
							zap.Error(writeErr),
							zap.String("raw_reason", writeErr.Error()))
					})
				}
			}
			if err != nil {
				if err != io.EOF && !errors.Is(err, sip.ErrCallEnded) {
					s.log.Debug("audio from modem stopped",
						zap.String("reason", "read error"),
						zap.Error(err),
						zap.String("number", call.Number()))
				}
				break
			}
		}
		fromLine.Close()
	})
	a.wg.Go(func() {
		remote := newLevelMeter(call, "remote_raw", s.log)
		a.toModem(stream, toFilter, newLevelMeter(filters.Send(remote), "remote_filtered", s.log))
	})
	return a, nil
}

// pump moves the audio and events of one voice stream until it ends.
func (a *audio) pump(stream modem.VoiceStream, out io.Writer) <-chan struct{} {
	done := make(chan struct{})
	a.wg.Go(func() {
		defer close(done)
		if _, err := io.Copy(out, stream); err != nil {
			a.s.log.Warn("audio from modem stopped",
				zap.String("reason", "read error"),
				zap.Error(err),
				zap.String("number", a.call.Number()))
		} else {
			a.s.log.Debug("audio from the modem stopped",
				zap.String("reason", "EOF"),
				zap.String("number", a.call.Number()),
				zap.String("raw_reason", "EOF"))
		}
	})
	a.wg.Go(func() {
		for {
			select {
			case event := <-stream.Events():
				a.voiceEvent(event)
			case <-done:
				return
			case <-a.ctx.Done():
				return
			}
		}
	})
	return done
}

// voiceEvent forwards DTMF from the line and ends the audio on events that mean the line hung up.
func (a *audio) voiceEvent(event modem.VoiceEvent) {
	switch event.Type {
	case modem.VoiceDTMF:
		select {
		case a.keys <- event.Digit:
		default:
			a.s.log.Warn("DTMF from the line dropped")
		}
	case modem.VoiceUnderrun:
		select {
		case a.underrun <- struct{}{}:
		default: // one resend is already pending
		}
	case modem.VoiceBusy:
		a.busyReport()
	case modem.VoiceDialTone, modem.VoiceLoopBreak:
		a.end(string(event.Type))
	case modem.VoiceSilence:
		if a.s.config.SilenceHangup {
			a.end(string(event.Type))
		}
	}
}

// busyReport handles one <DLE>b from the modem. The call ends only when enough
// reports arrive within the window, or never when the busy hangup is ignored.
// Each report is logged, so a false one can be told from a real busy line.
func (a *audio) busyReport() {
	cfg := a.s.config
	if cfg.IgnoreBusy {
		a.s.log.Info("busy report ignored",
			zap.String("entity", "modem"),
			zap.String("reason", "CALL_BUSY_HANGUP=false"),
			zap.String("number", a.call.Number()))
		return
	}
	need := max(cfg.BusyConfirms, 1)
	count := a.busy.hit(time.Now(), cfg.BusyWindow)
	if count < need {
		a.s.log.Info("busy report not confirmed yet",
			zap.String("entity", "modem"),
			zap.Int("reports", count),
			zap.Int("needed", need),
			zap.Duration("window", cfg.BusyWindow),
			zap.String("number", a.call.Number()))
		return
	}
	a.end(string(modem.VoiceBusy))
}

// sendKeys runs apart, as sending a key takes as long as the tone.
func (a *audio) sendKeys() {
	for {
		select {
		case key := <-a.keys:
			if err := a.call.SendDTMF(key); err != nil {
				a.s.log.Warn("could not send DTMF to Asterisk", zap.Error(err))
			}
		case <-a.ctx.Done():
			return
		}
	}
}

// toModem sends the audio of Asterisk to the line. It owns the voice stream,
// switching its direction in half duplex.
func (a *audio) toModem(stream modem.VoiceStream, received *io.PipeWriter, remote io.Reader) {
	log := a.s.log
	defer received.Close()
	var (
		config       = a.s.config
		transmitting bool
		lastVoice    time.Time
		tones        = toneGenerator{duration: config.DTMFDuration, level: config.DTMFLevel}
		frame        = make([]byte, frameBytes)
		last         []byte // the last block sent to the line, sent again on underrun
	)
	var pumped <-chan struct{}
	if stream != nil {
		pumped = a.pump(stream, received)
	}
	closeStream := func() {
		if stream == nil {
			return
		}
		if err := stream.Close(); err != nil {
			log.Error("failed to close voice stream", zap.Error(err),
				zap.String("entity", "voice_stream"))
		}
		<-pumped
		stream = nil
	}
	defer closeStream()

	// switchTo changes direction in half duplex.
	switchTo := func(transmit bool) bool {
		closeStream()
		open := a.s.line.Receive
		if transmit {
			open = a.s.line.Transmit
		}
		next, err := open(a.ctx)
		if err != nil {
			log.Error("failed to switch voice direction", zap.Error(err),
				zap.String("entity", "voice_stream"),
				zap.Bool("transmitting", transmit))
			a.end("voice stream failed")
			return false
		}
		stream, transmitting = next, transmit
		log.Info("voice direction", zap.Bool("transmitting", transmit))
		if transmit {
			// Nothing is received, but events still are.
			pumped = a.pump(stream, io.Discard)
		} else {
			pumped = a.pump(stream, received)
		}
		return true
	}

	// Close the stream as soon as the call is stopped, even while Read waits.
	chunks := make(chan []byte)
	a.wg.Go(func() {
		defer close(chunks)
		for {
			n, err := io.ReadFull(remote, frame)
			if n > 0 {
				select {
				case chunks <- append([]byte(nil), frame[:n]...):
				case <-a.ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	})

	for {
		var ended <-chan struct{}
		if !config.HalfDuplex {
			ended = pumped // the modem closed the stream by itself
		}
		select {
		case <-a.ctx.Done():
			return
		case <-ended:
			a.end("voice stream ended")
			return
		case <-a.underrun:
			// The modem ran out of audio: send the last block again, the closest
			// to what the line should hear.
			if last == nil || (config.HalfDuplex && !transmitting) {
				continue
			}
			for range config.UnderrunRepeats {
				if _, err := stream.Write(last); err != nil {
					log.Error("failed to resend audio to line", zap.Error(err),
						zap.String("entity", "voice_stream"))
					a.end("modem write failed")
					return
				}
			}
		case digit := <-a.call.DTMF():
			log.Info("DTMF from Asterisk", zap.String("digit", string(digit)))
			tones.queue(digit)
		case chunk, open := <-chunks:
			if !open {
				return
			}
			samples := toSamples(chunk)
			toneActive := tones.mix(samples)
			if a.rec != nil {
				a.rec.writeRemote(samples)
			}
			if config.HalfDuplex {
				if toneActive || level(samples) > config.HalfThreshold {
					lastVoice = time.Now()
					if !transmitting && !switchTo(true) {
						return
					}
				} else if transmitting && time.Since(lastVoice) > config.HalfHang && !switchTo(false) {
					return
				}
				if !transmitting {
					continue
				}
			}
			last = encode(samples, config.Format)
			if _, err := stream.Write(last); err != nil {
				log.Error("failed to send audio to line", zap.Error(err),
					zap.String("entity", "voice_stream"))
				a.end("modem write failed")
				return
			}
		}
	}
}

// decoder turns the modem audio into PCM16.
type decoder struct {
	src     io.Reader
	format  filter.Format
	pending []byte
}

// Read implements io.Reader, converting 8-bit audio (unsigned or signed) to PCM16 when the modem does not send PCM16.
func (d *decoder) Read(p []byte) (int, error) {
	if d.format == filter.PCM16 {
		return d.src.Read(p)
	}
	if len(d.pending) == 0 {
		buf := make([]byte, frameBytes/2)
		n, err := d.src.Read(buf)
		for _, b := range buf[:n] {
			d.pending = binary.LittleEndian.AppendUint16(d.pending, uint16(toPCM16(b, d.format)))
		}
		if n == 0 {
			return 0, err
		}
	}
	n := copy(p, d.pending)
	d.pending = d.pending[n:]
	return n, nil
}

// toSamples decodes little-endian PCM16 bytes, ignoring a trailing odd byte.
func toSamples(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// toPCM16 converts one 8-bit sample of format f to PCM16. Unsigned silence is 128,
// signed silence is 0.
func toPCM16(b byte, f filter.Format) int16 {
	if f == filter.PCMS8 {
		return int16(int8(b)) << 8
	}
	return int16(int(b)-128) << 8
}

// fromPCM16 converts a PCM16 sample to one 8-bit sample of format f, saturating
// at the limits of the format.
func fromPCM16(s int16, f filter.Format) byte {
	if f == filter.PCMS8 {
		return byte(int8(min(max((int(s)+128)>>8, -128), 127)))
	}
	return byte(min((int(s)+128)>>8, 127) + 128)
}

// encode writes samples in the 8-bit or 16-bit format of the modem.
func encode(samples []int16, format filter.Format) []byte {
	var out []byte
	for _, s := range samples {
		if format == filter.PCMU8 || format == filter.PCMS8 {
			out = append(out, fromPCM16(s, format))
		} else {
			out = binary.LittleEndian.AppendUint16(out, uint16(s))
		}
	}
	return out
}

// level returns the RMS amplitude of the samples.
func level(samples []int16) float64 {
	var sum float64
	for _, s := range samples {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(max(1, len(samples))))
}

// toneGenerator plays DTMF keys in the audio, since AT+VTS would interrupt the
// voice stream.
type toneGenerator struct {
	duration time.Duration
	level    float64 // amplitude of each of the two tones
	keys     []byte
	sample   int
}

var toneKeys = [4]string{"123A", "456B", "789C", "*0#D"}

// queue adds a key to be played by the next calls to mix.
func (t *toneGenerator) queue(digit byte) { t.keys = append(t.keys, digit) }

// mix replaces the audio with the queued keys and reports whether it did.
func (t *toneGenerator) mix(samples []int16) bool {
	on := int(t.duration * filter.SampleRate / time.Second)
	off := int(tonePause * filter.SampleRate / time.Second)
	used := false
	for i := range samples {
		if len(t.keys) == 0 {
			return used
		}
		used = true
		var v float64
		if t.sample < on {
			for row, keys := range toneKeys {
				for column := range keys {
					if keys[column] == t.keys[0] {
						x := 2 * math.Pi * float64(t.sample) / filter.SampleRate
						v = t.level * (math.Sin([4]float64{697, 770, 852, 941}[row]*x) +
							math.Sin([4]float64{1209, 1336, 1477, 1633}[column]*x))
					}
				}
			}
		}
		samples[i] = int16(min(max(v, math.MinInt16), math.MaxInt16))
		if t.sample++; t.sample >= on+off {
			t.keys, t.sample = t.keys[1:], 0
		}
	}
	return used
}
