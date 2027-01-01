/*
File: bridge_test.go
Description: Tests of the bridge package, using an emulated voice modem and fake SIP client and calls.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"encoding/binary"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"

	"github.com/liraRaphael/modem2sip-client/at"
	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

// port emulates a CX93010 in voice mode.
type port struct {
	r   *io.PipeReader
	w   *io.PipeWriter
	out chan []byte

	mu       sync.Mutex
	commands []string
	voice    bool
	played   int
	dial     string // answer to ATD
}

// newPort creates an emulated modem port that delivers its replies in order.
func newPort() *port {
	r, w := io.Pipe()
	p := &port{r: r, w: w, out: make(chan []byte, 256), dial: "OK"}
	go func() {
		for b := range p.out {
			w.Write(b)
		}
	}()
	return p
}

// Read returns the bytes sent by the emulated modem.
func (p *port) Read(b []byte) (int, error) { return p.r.Read(b) }

// Close closes the reading side of the port.
func (p *port) Close() error { return p.r.Close() }

// say queues bytes as if sent by the modem.
func (p *port) say(s string) { p.out <- []byte(s) }

// Write records AT commands and replies to them; in voice mode it counts the audio played.
func (p *port) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.voice {
		if len(b) == 2 && b[0] == 0x10 {
			p.voice = false
			p.say("\x10\x03\r\nOK\r\n")
		} else {
			p.played += len(b)
		}
		return len(b), nil
	}
	command := strings.TrimSuffix(string(b), "\r")
	p.commands = append(p.commands, command)
	switch {
	case command == "AT+VTR" || command == "AT+VRX" || command == "AT+VTX":
		p.voice = true
		p.say("\r\nCONNECT\r\n")
	case strings.HasPrefix(command, "ATD"):
		p.say("\r\n" + p.dial + "\r\n")
	default:
		p.say("\r\nOK\r\n")
	}
	return len(b), nil
}

// state returns the commands received and the number of audio bytes played.
func (p *port) state() ([]string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.commands), p.played
}

// call is a fake SIP call that records what is done to it.
type call struct {
	sip.Call // unused methods
	number   string
	done     chan struct{}
	once     sync.Once

	mu       sync.Mutex
	answered bool
	status   int
	keys     []byte
}

// newCall creates a fake call for the given number.
func newCall(number string) *call { return &call{number: number, done: make(chan struct{})} }

// Number returns the number of the call.
func (c *call) Number() string { return c.number }

// CallerID returns an empty caller ID.
func (c *call) CallerID() string { return "" }

// Done is closed when the call ends.
func (c *call) Done() <-chan struct{} { return c.done }

// DTMF returns a nil channel: the fake call sends no keys.
func (c *call) DTMF() <-chan byte { return nil }

// Transfers returns a nil channel: the fake call is never transferred.
func (c *call) Transfers() <-chan string { return nil }

// end finishes the call; it is safe to call more than once.
func (c *call) end() { c.once.Do(func() { close(c.done) }) }

// Answer marks the call as answered.
func (c *call) Answer() error { c.mu.Lock(); c.answered = true; c.mu.Unlock(); return nil }

// Reject records the status and ends the call.
func (c *call) Reject(status int) error {
	c.mu.Lock()
	c.status = status
	c.mu.Unlock()
	c.end()
	return nil
}

// Hangup ends the call.
func (c *call) Hangup(context.Context) error { c.end(); return nil }

// SendDTMF records the key.
func (c *call) SendDTMF(d byte) error {
	c.mu.Lock()
	c.keys = append(c.keys, d)
	c.mu.Unlock()
	return nil
}

// Read produces a square wave every 20 ms until the call ends.
func (c *call) Read(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, io.EOF
	case <-time.After(20 * time.Millisecond):
	}
	for i := 0; i+1 < len(p); i += 2 {
		// A 500 Hz square wave: the high pass filter would remove a constant.
		binary.LittleEndian.PutUint16(p[i:], uint16(int16(3000-6000*((i/16)%2))))
	}
	return len(p), nil
}

// Write discards the audio, failing with sip.ErrCallEnded after the call ends.
func (c *call) Write(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, sip.ErrCallEnded
	default:
		return len(p), nil
	}
}

// client is a fake SIP client with a single outgoing call.
type client struct {
	sip.Client
	incoming chan sip.Call
	dialed   chan sip.DialOptions
	call     *call
}

// Incoming returns the channel the tests use to deliver calls.
func (c *client) Incoming() <-chan sip.Call { return c.incoming }

// Dial records the options and returns the fake call.
func (c *client) Dial(_ context.Context, _ string, o sip.DialOptions) (sip.Call, error) {
	c.dialed <- o
	return c.call, nil
}

// eventually polls ok for about 5 seconds and fails the test if it never holds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for " + what)
}

// setup starts a bridge serving an emulated modem, stopped when the test ends.
func setup(t *testing.T, half bool) (*port, *client, *Bridge) {
	p := newPort()
	m := modem.New(p, modem.Options{Logger: zaptest.NewLogger(t)})
	s := &client{incoming: make(chan sip.Call, 2), dialed: make(chan sip.DialOptions, 2), call: newCall("s")}
	b := New(Config{
		Extension: "s", CallerIDWait: time.Second, RingTimeout: time.Second, Format: filter.PCMU8,
		HalfDuplex: half, HalfThreshold: 500, HalfHang: 100 * time.Millisecond,
		DTMFDuration: 100 * time.Millisecond, DTMFLevel: 5000,
	}, s, func() filter.Call { return filter.NewCall(filter.Config{DisableNoiseReduction: true}) }, zaptest.NewLogger(t))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- b.Serve(ctx, m) }()
	t.Cleanup(func() {
		cancel()
		<-done
		m.Close()
	})
	return p, s, b
}

// released returns a check that the last commands put the line back on-hook.
func released(p *port) func() bool {
	return func() bool {
		commands, _ := p.state()
		return len(commands) > 2 && slices.Equal(commands[len(commands)-2:], []string{"AT+VLS=0", "ATH"})
	}
}

// TestCallFromLine verifies a call from the line: caller ID, audio, DTMF, busy rejection and hang up.
func TestCallFromLine(t *testing.T) {
	p, s, _ := setup(t, false)
	p.say("\r\nRING\r\n\r\nNMBR = 5511999\r\nNAME = Ana\r\n")

	options := <-s.dialed
	if options.CallerID != "5511999" || options.CallerName != "Ana" {
		t.Errorf("caller = %+v", options)
	}
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })

	p.say("\x10/\x107\x10~")
	eventually(t, "DTMF", func() bool {
		s.call.mu.Lock()
		defer s.call.mu.Unlock()
		return string(s.call.keys) == "7"
	})

	busy := newCall("123")
	s.incoming <- busy
	<-busy.done
	if busy.status != statusBusy {
		t.Errorf("second call: status %d", busy.status)
	}

	p.say("\x10b") // the line hangs up
	<-s.call.done
	eventually(t, "line released", released(p))
}

// TestVoiceSetupBeforeLine verifies that the voice settings are sent, in voice
// class, before the call takes the line.
func TestVoiceSetupBeforeLine(t *testing.T) {
	p, s, b := setup(t, false)
	b.config.VoiceSetup = func(line at.ATFixedLine) error { return line.SetTxGain(128) }
	s.incoming <- newCall("4002")
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 0 })
	commands, _ := p.state()
	want := []string{"AT+FCLASS=8", "AT+VGT=128", "AT+VLS=1", "ATD4002"}
	if len(commands) < len(want) || !slices.Equal(commands[:len(want)], want) {
		t.Errorf("sent %q, expected to start with %q", commands, want)
	}
}

// TestCallToLine verifies a call from Asterisk to the line in full and half duplex.
func TestCallToLine(t *testing.T) {
	for name, half := range map[string]bool{"full duplex": false, "half duplex": true} {
		t.Run(name, func(t *testing.T) {
			p, s, b := setup(t, half)
			c := newCall("4002")
			s.incoming <- c
			eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })
			commands, _ := p.state()
			// The modem is put in voice class first, when it is not known to be in it.
			first := 0
			if len(commands) > 0 && commands[0] == "AT+FCLASS=8" {
				first = 1
			}
			if len(commands) < first+3 || commands[first] != "AT+VLS=1" || commands[first+1] != "ATD4002" || !c.answered {
				t.Errorf("sent %q, answered %v", commands, c.answered)
			}
			if !half {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				if _, err := b.Raw(ctx, "ATI"); err != ErrLineBusy {
					t.Errorf("raw command during a call: %v", err)
				}
				if sent, _ := p.state(); slices.Contains(sent, "ATI") {
					t.Error("raw command reached the modem during a call")
				}
			}
			// A raw command blocks until the call ends, and is then sent.
			result := make(chan error, 1)
			go func() {
				_, err := b.Raw(context.Background(), "AT+GMM")
				result <- err
			}()
			select {
			case err := <-result:
				t.Errorf("raw command did not wait for the call: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			c.end() // Asterisk hangs up
			if err := <-result; err != nil {
				t.Errorf("raw command after the call: %v", err)
			}
			eventually(t, "line released", func() bool {
				sent, _ := p.state()
				return len(sent) > 0 && sent[len(sent)-1] == "AT+GMM" && slices.Contains(sent, "ATH")
			})
		})
	}
}

// TestLineBusy verifies that a busy line rejects the SIP call and is released.
func TestLineBusy(t *testing.T) {
	p, s, _ := setup(t, false)
	p.dial = "BUSY"
	c := newCall("4002")
	s.incoming <- c
	<-c.done
	if c.status != statusBusy {
		t.Errorf("status %d", c.status)
	}
	eventually(t, "line released", released(p))
}
