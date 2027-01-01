/*
File: voice_test.go
Description: Unit tests of voice streams and of raw, canceled, timed out and prompted
commands, using a scripted port.
Authors: liraRaphael and Claude (AI)
*/

package modem

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptPort replies to each write according to a script.
type scriptPort struct {
	r     *io.PipeReader
	w     *io.PipeWriter
	out   chan []byte
	reply func(written string) string

	mu      sync.Mutex
	written bytes.Buffer
}

// newScript returns a connection over a scriptPort driven by reply.
func newScript(reply func(string) string, options Options) (*connection, *scriptPort) {
	r, w := io.Pipe()
	p := &scriptPort{r: r, w: w, reply: reply, out: make(chan []byte, 64)}
	go func() {
		for b := range p.out {
			w.Write(b)
		}
	}()
	return newConnection(p, options), p
}

// Read returns the scripted replies.
func (p *scriptPort) Read(b []byte) (int, error) { return p.r.Read(b) }

// Close closes the reading side of the port.
func (p *scriptPort) Close() error { return p.r.Close() }

// Write records b and queues the scripted reply to it.
func (p *scriptPort) Write(b []byte) (int, error) {
	p.mu.Lock()
	p.written.Write(b)
	p.mu.Unlock()
	if reply := p.reply(string(b)); reply != "" {
		p.out <- []byte(reply)
	}
	return len(b), nil
}

// sent returns everything written to the port so far.
func (p *scriptPort) sent() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.written.String()
}

// TestVoiceDuplex verifies audio, DLE shielding and events of a duplex stream.
func TestVoiceDuplex(t *testing.T) {
	c, port := newScript(func(w string) string {
		switch w {
		case "AT+VTR\r":
			// audio, a shielded DTMF key repeated, a busy tone and more audio
			return "\r\nCONNECT\r\nab\x10\x10c\x10/\x105\x105\x10~\x10bd"
		case "\x10^":
			return "ef\x10\x03\r\nOK\r\n"
		case "AT\r":
			return "OK\r\n"
		}
		return ""
	}, Options{})
	defer c.Close()

	v, err := c.StartVoice(context.Background(), []byte("AT+VTR"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendAT([]byte("AT")); err != ErrVoiceActive {
		t.Errorf("command during voice: %v", err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(v, got); err != nil {
		t.Fatal(err)
	}
	for _, want := range []VoiceEvent{{VoiceDTMF, '5', '5'}, {VoiceBusy, 0, 'b'}} {
		select {
		case e := <-v.Events():
			if e != want {
				t.Errorf("event %+v, expected %+v", e, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no event")
		}
	}
	if _, err := v.Write([]byte{1, dle, 2}); err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	tail, _ := io.ReadAll(v)
	if all := string(got) + string(tail); all != "ab\x10cdef" {
		t.Errorf("audio %q", all)
	}
	if !strings.Contains(port.sent(), "\x01\x10\x10\x02\x10^") {
		t.Errorf("sent %q", port.sent())
	}
	if r, err := c.SendAT([]byte("AT")); err != nil || r != "OK" {
		t.Errorf("command after voice: %q, %v", r, err)
	}
}

// TestVoiceUnderrun verifies that DLE u is reported as an underrun and is not audio.
func TestVoiceUnderrun(t *testing.T) {
	c, _ := newScript(func(w string) string {
		if w == "AT+VTR\r" {
			return "\r\nCONNECT\r\nab\x10uc"
		}
		return ""
	}, Options{})
	defer c.Close()

	v, err := c.StartVoice(context.Background(), []byte("AT+VTR"))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 3)
	if _, err := io.ReadFull(v, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "abc" {
		t.Errorf("audio %q, expected \"abc\"", got)
	}
	select {
	case e := <-v.Events():
		if e.Type != VoiceUnderrun || e.Code != 'u' {
			t.Errorf("event %+v, expected an underrun", e)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
}

// TestVoiceTransmit verifies that a transmit stream starts and closes.
func TestVoiceTransmit(t *testing.T) {
	c, _ := newScript(func(w string) string {
		switch w {
		case "AT+VTX\r":
			return "\r\nCONNECT\r\n"
		case "\x10\x03":
			return "\r\nOK\r\n"
		}
		return ""
	}, Options{})
	defer c.Close()

	v, err := c.StartVoice(context.Background(), []byte("AT+VTX"))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestRawCancelTimeoutAndPrompt verifies SendRaw, cancellation, timeout with
// resync, prompted commands and CME errors.
func TestRawCancelTimeoutAndPrompt(t *testing.T) {
	late := make(chan struct{}, 1)
	c, port := newScript(func(w string) string {
		switch {
		case w == "ATI\r":
			return "ATI\r\r\n56000\r\n\r\nOK\r\n"
		case w == "ATD1\r":
			late <- struct{}{}
			return ""
		case w == "\r":
			return "\r\nNO CARRIER\r\n"
		case w == "AT+SLOW\r":
			return ""
		case w == "AT\r":
			return "\r\nOK\r\n\r\nOK\r\n" // the late answer and the resync one
		case w == "AT+CMGS=1\r":
			return "\r\n> "
		case strings.HasSuffix(w, "\x1a"):
			return "\r\n+CMGS: 1\r\n\r\nOK\r\n"
		case w == "AT+CPIN?\r":
			return "\r\n+CME ERROR: 10\r\n"
		}
		return ""
	}, Options{CommandTimeout: 300 * time.Millisecond})
	defer c.Close()

	raw, err := c.SendRaw(context.Background(), []byte("ATI"))
	if want := "ATI\r\r\n56000\r\n\r\nOK\r\n"; err != nil || raw != want {
		t.Errorf("SendRaw = %q, %v", raw, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-late; cancel() }()
	if _, err := c.SendATContext(ctx, []byte("ATD1")); err != context.Canceled {
		t.Errorf("canceled dial: %v", err)
	}

	if r, err := c.SendAT([]byte("AT+SLOW")); err != ErrTimeout {
		t.Log(r, port.sent())
		t.Errorf("slow command: %v", err)
	}
	if r, err := c.SendPrompt(context.Background(), []byte("AT+CMGS=1"), []byte("hi")); err != nil || r != "+CMGS: 1\nOK" {
		t.Errorf("prompt = %q, %v", r, err)
	}
	if !strings.Contains(port.sent(), "AT+SLOW\rAT\rAT+CMGS=1\rhi\x1a") {
		t.Errorf("sent %q", port.sent())
	}
	if r, err := c.SendAT([]byte("AT+CPIN?")); err != nil || r != "+CME ERROR: 10" {
		t.Errorf("CME error = %q, %v", r, err)
	}
}

// TestCommandsWaitOutsideVoice verifies that a command during a stream never reaches
// the port, and that the stream is left with DLE ! before the next command is sent.
func TestCommandsWaitOutsideVoice(t *testing.T) {
	c, port := newScript(func(w string) string {
		switch w {
		case "AT+VRX\r":
			return "\r\nCONNECT\r\n"
		case "\x10!":
			return "\x10\x03\r\nOK\r\n"
		case "ATH\r":
			return "\r\nOK\r\n"
		}
		return ""
	}, Options{})
	defer c.Close()

	v, err := c.StartVoice(context.Background(), []byte("AT+VRX"))
	if err != nil {
		t.Fatal(err)
	}
	before := port.sent()
	for _, command := range []string{"ATH", "AT+VTR", "ATZ", "AT+FCLASS=0"} {
		if _, err := c.SendAT([]byte(command)); err != ErrVoiceActive {
			t.Errorf("%s during voice: %v, want ErrVoiceActive", command, err)
		}
	}
	if port.sent() != before {
		t.Errorf("commands reached the modem during voice: %q", strings.TrimPrefix(port.sent(), before))
	}

	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := c.SendAT([]byte("ATH")); err != nil || r != "OK" {
		t.Fatalf("ATH after voice: %q, %v", r, err)
	}
	if !strings.HasSuffix(port.sent(), "\x10!ATH\r") {
		t.Errorf("sent %q, want the stream left with DLE ! before ATH", port.sent())
	}
}
