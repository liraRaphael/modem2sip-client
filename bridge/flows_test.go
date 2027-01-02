/*
File: flows_test.go
Description: Tests of the call flows added to the bridge: IVR, line dial, answer after rings and maximum duration, run on the emulated modem of bridge_test.go.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"

	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

// keyCall is a fake call that receives the keys sent to keys and counts the
// audio written to it.
type keyCall struct {
	*call
	keys chan byte

	mu      sync.Mutex
	written int
}

// DTMF returns the keys the test sends.
func (c *keyCall) DTMF() <-chan byte { return c.keys }

// Write counts the audio sent to the caller.
func (c *keyCall) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.written += len(p)
	c.mu.Unlock()
	return c.call.Write(p)
}

// audio returns the bytes written to the call so far.
func (c *keyCall) audio() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written
}

// setupWith is setup with the given configuration.
func setupWith(t *testing.T, cfg Config) (*port, *client, *Bridge) {
	t.Helper()
	p := newPort()
	m := modem.New(p, modem.Options{Logger: zaptest.NewLogger(t)})
	s := &client{incoming: make(chan sip.Call, 2), dialed: make(chan sip.DialOptions, 2), call: newCall("s")}
	b := New(cfg, s, func() filter.Call { return filter.NewCall(filter.Config{DisableNoiseReduction: true}) }, zaptest.NewLogger(t))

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

// flowConfig returns a configuration with the IVR and the line dial enabled.
func flowConfig() Config {
	return Config{
		Extension: "s", CallerIDWait: time.Second, RingTimeout: time.Second, Format: filter.PCMU8,
		HalfThreshold: 500, HalfHang: 100 * time.Millisecond,
		DTMFDuration: 100 * time.Millisecond, DTMFLevel: 5000,
		Tones: ToneConfig{
			ReferenceHz: 440, Tempo: 60, Level: 8000,
			DialOn: 2, DialOff: 2, BusyOn: 0.5, BusyOff: 0.5, BusyFor: 300 * time.Millisecond,
		},
		IVRExtension: "ivr", IVRMin: 0, IVRMax: 300, IVRMaxDigits: 11, IVRTerminator: '#', IVRTimeout: 2 * time.Second,
		LineDialPrefix: "1", LineDialDigits: 4, LineDialTimeout: 2 * time.Second,
	}
}

// keysTo sends the keys to the call, one by one.
func keysTo(c *keyCall, keys string) {
	for i := range len(keys) {
		c.keys <- keys[i]
	}
}

// dtmfFromLine is the modem report of a key pressed on the line.
func dtmfFromLine(key byte) string { return "\x10/\x10" + string(key) + "\x10~" }

// waitCallEnded waits until the call is hung up, failing the test otherwise.
func waitCallEnded(t *testing.T, c sip.Call) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("call not ended")
	}
}

// silent checks that nothing is dialed for a while.
func silent(t *testing.T, s *client) {
	t.Helper()
	select {
	case o := <-s.dialed:
		t.Fatalf("dialed %+v too early", o)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestIVRDialsTheNumber verifies that the digits collected from Asterisk are dialed on the line.
func TestIVRDialsTheNumber(t *testing.T) {
	p, s, _ := setupWith(t, flowConfig())
	c := &keyCall{call: newCall("ivr"), keys: make(chan byte, 16)}
	s.incoming <- c

	eventually(t, "dial tone to Asterisk", func() bool { return c.audio() > 0 })
	keysTo(c, "12#")
	eventually(t, "the number dialed on the line", func() bool {
		commands, _ := p.state()
		return slices.Contains(commands, "ATD12;")
	})
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })

	c.end()
	eventually(t, "line released", released(p))
}

// TestDialDelayWaitsBeforeDialing verifies that the number is dialed in command
// mode at once, and that the line is taken only after DialDelay has passed.
func TestDialDelayWaitsBeforeDialing(t *testing.T) {
	cfg := flowConfig()
	cfg.DialDelay = time.Second
	p, s, _ := setupWith(t, cfg)
	c := &keyCall{call: newCall("ivr"), keys: make(chan byte, 16)}
	s.incoming <- c

	eventually(t, "dial tone to Asterisk", func() bool { return c.audio() > 0 })
	keysTo(c, "12#")
	eventually(t, "the number dialed", func() bool {
		commands, _ := p.state()
		return slices.Contains(commands, "ATD12;")
	})
	time.Sleep(500 * time.Millisecond)
	if commands, _ := p.state(); slices.Contains(commands, "AT+VLS=1") {
		t.Fatal("the line was taken before DialDelay passed")
	}
	eventually(t, "the line taken after the delay", func() bool {
		commands, _ := p.state()
		return slices.Contains(commands, "AT+VLS=1")
	})

	c.end()
	eventually(t, "line released", released(p))
}

// TestIVROutOfRangeHearsBusy verifies that a number out of range is not dialed, and the call ends with the busy tone.
func TestIVROutOfRangeHearsBusy(t *testing.T) {
	p, s, _ := setupWith(t, flowConfig())
	c := &keyCall{call: newCall("ivr"), keys: make(chan byte, 16)}
	s.incoming <- c

	eventually(t, "dial tone to Asterisk", func() bool { return c.audio() > 0 })
	before := c.audio()
	keysTo(c, "301#")
	waitCallEnded(t, c)

	if c.status != 0 {
		t.Errorf("the call was rejected with %d; the IVR answers it", c.status)
	}
	commands, _ := p.state()
	for _, command := range commands {
		if len(command) > 3 && command[:3] == "ATD" {
			t.Errorf("dialed %q for an out of range number", command)
		}
	}
	// Only the busy tone is played after the digits, so the audio grows.
	if c.audio() <= before {
		t.Error("no busy tone was played to the caller")
	}
}

// TestIVRLineBusyHearsBusy verifies that a busy line ends the IVR call with the busy tone.
func TestIVRLineBusyHearsBusy(t *testing.T) {
	cfg := flowConfig()
	p, s, _ := setupWith(t, cfg)
	p.dial = "BUSY"
	c := &keyCall{call: newCall("ivr"), keys: make(chan byte, 16)}
	s.incoming <- c

	eventually(t, "dial tone to Asterisk", func() bool { return c.audio() > 0 })
	before := c.audio()
	keysTo(c, "12#")
	waitCallEnded(t, c)

	if c.status != 0 {
		t.Errorf("the call was rejected with %d; the IVR answers it", c.status)
	}
	if c.audio() <= before {
		t.Error("no busy tone was played to the caller")
	}
	eventually(t, "line released", released(p))
}

// TestAnswerAfterRings verifies that Asterisk is called only after the set number of rings.
func TestAnswerAfterRings(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.AnswerAfterRings = 3
	p, s, _ := setupWith(t, cfg)

	// The first ring starts the call; the caller ID comes before the second.
	p.say("\r\nRING\r\n\r\nNMBR = 5511999\r\nNAME = Ana\r\n")
	silent(t, s)
	p.say("\r\nRING\r\n")
	silent(t, s)
	p.say("\r\nRING\r\n")
	select {
	case options := <-s.dialed:
		if options.CallerID != "5511999" {
			t.Errorf("caller ID %q", options.CallerID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Asterisk not called after the third ring")
	}
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })

	s.call.end()
	eventually(t, "line released", released(p))
}

// TestAnswerAfterRingsGivesUp verifies that a line which stops ringing before the set rings is not answered.
func TestAnswerAfterRingsGivesUp(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.AnswerAfterRings = 3
	cfg.RingTimeout = 200 * time.Millisecond
	p, s, _ := setupWith(t, cfg)

	p.say("\r\nRING\r\n\r\nNMBR = 5511999\r\nNAME = Ana\r\n")
	p.say("\r\nRING\r\n")
	select {
	case <-s.dialed:
		t.Fatal("Asterisk called although the line stopped ringing")
	case <-time.After(time.Second):
	}
	commands, _ := p.state()
	if slices.Contains(commands, "AT+VLS=1") {
		t.Errorf("the line was answered: %q", commands)
	}
}

// TestMaxDurationEndsCall verifies that a connected call ends after the maximum duration.
func TestMaxDurationEndsCall(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.MaxDuration = 400 * time.Millisecond
	p, s, _ := setupWith(t, cfg)

	c := newCall("4002")
	s.incoming <- c
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })
	waitCallEnded(t, c)
	eventually(t, "line released", released(p))
}

// TestZeroMaxDurationHasNoLimit verifies that a zero maximum duration does not end the call.
func TestZeroMaxDurationHasNoLimit(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.MaxDuration = 0
	p, s, _ := setupWith(t, cfg)

	c := newCall("4002")
	s.incoming <- c
	eventually(t, "audio on the line", func() bool { _, played := p.state(); return played > 800 })
	select {
	case <-c.done:
		t.Fatal("call ended with a zero maximum duration")
	case <-time.After(time.Second):
	}
	c.end()
	eventually(t, "line released", released(p))
}

// TestLineDialConnects verifies that a caller on the line dials an extension and is connected to it.
func TestLineDialConnects(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.LineDial = true
	p, s, _ := setupWith(t, cfg)

	p.say("\r\nRING\r\n\r\nNMBR = 5511999\r\nNAME = Ana\r\n")
	eventually(t, "dial tone on the line", func() bool { _, played := p.state(); return played > 0 })
	for _, key := range []byte("1001") {
		p.say(dtmfFromLine(key))
	}

	select {
	case options := <-s.dialed:
		if options.CallerID != "5511999" {
			t.Errorf("caller ID %q", options.CallerID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the extension was not dialed")
	}
	commands, _ := p.state()
	if !slices.Contains(commands, "AT+VLS=1") {
		t.Errorf("the line was not answered: %q", commands)
	}

	s.call.end()
	eventually(t, "line released", released(p))
}

// TestLineDialWrongExtensionHearsBusy verifies that an extension without the prefix is not dialed and the caller hears busy.
func TestLineDialWrongExtensionHearsBusy(t *testing.T) {
	cfg := flowConfig()
	cfg.IVRExtension = ""
	cfg.LineDial = true
	p, s, _ := setupWith(t, cfg)

	p.say("\r\nRING\r\n\r\nNMBR = 5511999\r\nNAME = Ana\r\n")
	eventually(t, "dial tone on the line", func() bool { _, played := p.state(); return played > 0 })
	for _, key := range []byte("2001") {
		p.say(dtmfFromLine(key))
	}

	eventually(t, "line released", released(p))
	select {
	case o := <-s.dialed:
		t.Errorf("dialed for a wrong extension: %+v", o)
	default:
	}
}

// TestSIPDisabled verifies that without SIP a ring does not touch the line, which
// is left to the raw commands.
func TestSIPDisabled(t *testing.T) {
	p := newPort()
	m := modem.New(p, modem.Options{Logger: zaptest.NewLogger(t)})
	b := New(Config{}, nil, nil, zaptest.NewLogger(t))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- b.Serve(ctx, m) }()
	t.Cleanup(func() {
		cancel()
		<-done
		m.Close()
	})

	p.say("\r\nRING\r\n")
	eventually(t, "raw command", func() bool {
		_, err := b.Raw(context.Background(), "ATI")
		return err == nil
	})
	time.Sleep(50 * time.Millisecond)
	commands, _ := p.state()
	if slices.ContainsFunc(commands, func(command string) bool { return command != "ATI" }) {
		t.Errorf("sent %q, want only the raw command", commands)
	}
}
