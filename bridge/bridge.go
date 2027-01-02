/*
File: bridge.go
Description: Call control of the gateway: defines the bridge and its configuration, watches the modem and SIP for new calls and refuses those that cannot be handled.
Authors: liraRaphael and Claude (AI)
*/

// Package bridge controls the calls: it joins the phone line, through the
// modem, to Asterisk, through SIP.
package bridge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/at"
	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

var (
	// ErrNoModem is returned while the modem is disconnected.
	ErrNoModem = errors.New("modem is not connected")
	errLost    = errors.New("modem connection lost")
	// ErrLineBusy is returned when a raw command gives up waiting for the line.
	ErrLineBusy = errors.New("a call is using the modem")
)

// SIP statuses given to calls from Asterisk that cannot reach the line.
const (
	statusNotFound    = 404
	statusUnavailable = 480
	statusBusy        = 486
	statusNoService   = 503
)

// flashSettle is the wait after a transfer before hanging up.
const flashSettle = time.Second

// heartbeatEvery is how often the event loop logs that it is alive.
const heartbeatEvery = 30 * time.Second

// Config sets how calls are handled.
type Config struct {
	GSM       bool
	Extension string // Asterisk extension that receives the calls of the line
	// CallerIDWait is how long to wait for the caller ID before dialing.
	CallerIDWait time.Duration
	// RingTimeout without a RING means the caller gave up.
	RingTimeout time.Duration
	// DialDelay waits after the number is dialed, before the voice settings and the
	// line are taken. Zero takes the line at once.
	DialDelay time.Duration

	// VoiceSetup configures the voice mode of the modem before each call takes
	// the line, as a modem may lose these settings after ATZ, a country change or
	// the previous call. Nil sends nothing.
	VoiceSetup func(at.ATFixedLine) error

	// Format is the audio of the modem.
	Format     filter.Format
	HalfDuplex bool
	// HalfThreshold is the RMS from Asterisk that switches to transmitting, and
	// HalfHang the silence that switches back.
	HalfThreshold float64
	HalfHang      time.Duration

	SilenceHangup bool
	// IgnoreBusy keeps the call going on <DLE>b reports. The zero value hangs up.
	IgnoreBusy bool
	// BusyConfirms is how many busy reports within BusyWindow end the call. Zero
	// or one ends it at the first report.
	BusyConfirms int
	BusyWindow   time.Duration
	EarlyMedia   bool
	DTMFDuration  time.Duration
	DTMFLevel     float64

	// MaxDuration ends a connected call after this time. Zero means no limit.
	MaxDuration time.Duration
	// UnderrunRepeats is how many times the last audio block is sent again when
	// the modem reports an underrun. Zero disables it.
	UnderrunRepeats int
	// AnswerAfterRings holds a call from the line until the line has rung this
	// many times, so that other phones on the line can answer first. Zero and one
	// call Asterisk at once.
	AnswerAfterRings int

	// Recording writes each call to a WAV file in RecordPath. With RecordStereo
	// the line is the left channel and Asterisk the right.
	Recording    bool
	RecordPath   string
	RecordStereo bool

	// Tones are the dial tone and the busy tone.
	Tones ToneConfig

	// IVRExtension is the number that starts the IVR: calls from Asterisk to it
	// collect digits before the line is dialed. Empty disables the IVR. The digits
	// are dialed when they are between IVRMin and IVRMax, and at most IVRMaxDigits
	// long, ended by IVRTerminator or by IVRTimeout between keys.
	IVRExtension  string
	IVRMin        int
	IVRMax        int
	IVRMaxDigits  int
	IVRTerminator byte
	IVRTimeout    time.Duration

	// LineDial lets a caller on the line dial an extension of Asterisk: it hears
	// dial tone and presses LineDialDigits keys that start with LineDialPrefix.
	// Each key must come within LineDialTimeout.
	LineDial        bool
	LineDialPrefix  string
	LineDialDigits  int
	LineDialTimeout time.Duration
}

// Bridge handles one call at a time, as there is one phone line.
type Bridge struct {
	config    Config
	sip       sip.Client
	newFilter func() filter.Call
	log       *zap.Logger

	// line is held by a call from start to end, and by each raw command, so
	// that no raw command reaches the modem during a call.
	line chan struct{}

	mu    sync.Mutex // guards modem
	modem modem.Modem
}

// New creates a bridge. newFilter creates the audio filters of one call, for
// PCM16 audio. A nil client disables SIP: the modem events are only logged and
// the line is left to the raw commands.
func New(config Config, client sip.Client, newFilter func() filter.Call, log *zap.Logger) *Bridge {
	if log == nil {
		log = zap.NewNop()
	}
	return &Bridge{config: config, sip: client, newFilter: newFilter, log: log, line: make(chan struct{}, 1)}
}

// Raw sends one command to the modem and returns its bytes as received. During
// a call it blocks until the call ends, or fails with ErrLineBusy when ctx ends
// first, without sending anything.
func (b *Bridge) Raw(ctx context.Context, command string) (string, error) {
	select {
	case b.line <- struct{}{}:
	default:
		b.log.Info("AT command waiting for the line to be free")
		select {
		case b.line <- struct{}{}:
		case <-ctx.Done():
			return "", ErrLineBusy
		}
	}
	defer func() { <-b.line }()
	if ctx.Err() != nil {
		return "", ErrLineBusy
	}

	b.mu.Lock()
	m := b.modem
	b.mu.Unlock()
	if m == nil {
		return "", ErrNoModem
	}
	return m.SendRaw(ctx, []byte(command))
}

// setModem sets the connected modem, or nil when there is none.
func (b *Bridge) setModem(m modem.Modem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.modem = m
}

// incoming delivers the calls of Asterisk. Without SIP it is nil, so never ready.
func (b *Bridge) incoming() <-chan sip.Call {
	if b.sip == nil {
		return nil
	}
	return b.sip.Incoming()
}

// Offline refuses the calls of Asterisk for a while, with the modem gone.
func (b *Bridge) Offline(ctx context.Context, wait time.Duration) {
	after := time.After(wait)
	for {
		select {
		case <-ctx.Done():
			return
		case <-after:
			return
		case call := <-b.incoming():
			b.reject(call, statusNoService)
		}
	}
}

// Serve handles calls until ctx ends or the modem is lost.
func (b *Bridge) Serve(ctx context.Context, m modem.Modem) error {
	b.setModem(m)

	var (
		events chan modem.Event // of the current call
		done   chan struct{}    // nil while idle
		cancel context.CancelFunc
	)
	start := func(run func(context.Context, *session)) {
		sessionCtx, stop := context.WithCancel(ctx)
		events, done, cancel = make(chan modem.Event, 64), make(chan struct{}), stop
		s := &session{Bridge: b, m: m, events: events}
		if !b.config.GSM {
			s.line = at.NewATFixedLine(m)
		}
		go func(done chan struct{}) {
			defer close(done)
			defer stop()
			// Waits for a raw command in progress, then holds the line.
			select {
			case b.line <- struct{}{}:
			case <-sessionCtx.Done():
				return
			}
			defer func() { <-b.line }()
			run(sessionCtx, s)
		}(done)
	}
	stop := func() {
		if done != nil {
			cancel()
			<-done
			done = nil
		}
	}
	defer stop()
	// Runs before stop, so that a waiting raw command finds no modem.
	defer b.setModem(nil)

	// The heartbeat shows the loop is alive while the line is silent, so a
	// missing RING can be told from a loop that stopped.
	heartbeat := time.NewTicker(heartbeatEvery)
	defer heartbeat.Stop()
	seen := 0 // events handled since the last heartbeat
	b.log.Info("event loop started", zap.String("entity", "modem"))

	for {
		select {
		case <-ctx.Done():
			b.log.Info("event loop stopped", zap.String("entity", "modem"), zap.String("reason", "context canceled"))
			return nil
		case <-heartbeat.C:
			b.log.Debug("event loop alive",
				zap.String("entity", "modem"),
				zap.Int("events_since_last", seen),
				zap.Bool("call_in_progress", done != nil),
				zap.Bool("sip_enabled", b.sip != nil))
			seen = 0
		case event, open := <-m.Events():
			if !open {
				b.log.Warn("modem events channel closed; event loop stopping", zap.String("entity", "modem"))
				return errLost
			}
			seen++
			b.log.Debug("modem event received",
				zap.String("entity", "modem"),
				zap.String("event_type", string(event.Type)),
				zap.String("raw_line", event.Line),
				zap.Bool("line_state_reported", event.Line != ""))
			if event.Type == modem.EventRinging {
				b.log.Info("RING: the line is ringing", zap.Bool("call_in_progress", done != nil), zap.Bool("sip_enabled", b.sip != nil))
			}
			switch {
			case b.sip == nil:
				if event.Type == modem.EventRinging {
					b.log.Info("RING not bridged: SIP is disabled", zap.String("entity", "modem"))
				}
			case done != nil:
				if event.Type == modem.EventRinging {
					b.log.Info("RING forwarded to the call in progress", zap.String("entity", "modem"))
				}
				select {
				case events <- event:
				default:
					b.log.Warn("line event dropped",
						zap.String("entity", "modem"),
						zap.String("event_type", string(event.Type)))
				}
			case event.Type == modem.EventRinging && b.config.GSM:
				b.log.Warn("GSM calls are not bridged: their audio is not supported")
			case event.Type == modem.EventRinging:
				b.log.Info("RING starts a call from the line", zap.String("entity", "modem"))
				start(func(ctx context.Context, s *session) { s.fromLine(ctx) })
			}
		case call := <-b.incoming():
			// A call that just finished must not make the line look busy.
			select {
			case <-done:
				done = nil
			default:
			}
			switch {
			case b.config.GSM:
				b.reject(call, statusNoService)
			case done != nil:
				b.log.Warn("line busy; call rejected",
					zap.String("entity", "sip_call"),
					zap.String("number", call.Number()))
				b.reject(call, statusBusy)
			case b.config.IVRExtension != "" && call.Number() == b.config.IVRExtension:
				start(func(ctx context.Context, s *session) { s.ivr(ctx, call) })
			default:
				start(func(ctx context.Context, s *session) { s.toLine(ctx, call) })
			}
		case <-done:
			done = nil
			b.log.Debug("line idle",
				zap.String("entity", "modem"),
				zap.String("raw_state", "line_idle"))
		}
	}
}

// reject refuses a SIP call with the given status, logging any failure.
func (b *Bridge) reject(call sip.Call, status int) {
	b.log.Info("call rejected",
		zap.String("entity", "sip_call"),
		zap.String("number", call.Number()),
		zap.Int("sip_status", status))
	if err := call.Reject(status); err != nil {
		b.log.Warn("SIP reject failed", zap.Error(err))
	}
}

// statusFor translates the answer of a failed dial to a SIP status.
func statusFor(err error) int {
	switch text := err.Error(); {
	case strings.Contains(text, "BUSY"):
		return statusBusy
	case strings.Contains(text, "NO ANSWER"):
		return statusUnavailable
	case strings.Contains(text, "invalid phone number"):
		return statusNotFound
	default:
		return statusNoService
	}
}
