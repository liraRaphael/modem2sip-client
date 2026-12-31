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

// Config sets how calls are handled.
type Config struct {
	GSM       bool
	Extension string // Asterisk extension that receives the calls of the line
	// CallerIDWait is how long to wait for the caller ID before dialing.
	CallerIDWait time.Duration
	// RingTimeout without a RING means the caller gave up.
	RingTimeout time.Duration

	// Format is the audio of the modem.
	Format     filter.Format
	HalfDuplex bool
	// HalfThreshold is the RMS from Asterisk that switches to transmitting, and
	// HalfHang the silence that switches back.
	HalfThreshold float64
	HalfHang      time.Duration

	SilenceHangup bool
	EarlyMedia    bool
	DTMFDuration  time.Duration
	DTMFLevel     float64
}

// Bridge handles one call at a time, as there is one phone line.
type Bridge struct {
	config    Config
	sip       sip.Client
	newFilter func() filter.Call
	log       *zap.Logger

	mu    sync.Mutex // guards modem
	modem modem.Modem
}

// New creates a bridge. newFilter creates the audio filters of one call, for
// PCM16 audio.
func New(config Config, client sip.Client, newFilter func() filter.Call, log *zap.Logger) *Bridge {
	if log == nil {
		log = zap.NewNop()
	}
	return &Bridge{config: config, sip: client, newFilter: newFilter, log: log}
}

// Raw sends one command to the modem and returns its bytes as received.
func (b *Bridge) Raw(ctx context.Context, command string) (string, error) {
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

// Offline refuses the calls of Asterisk for a while, with the modem gone.
func (b *Bridge) Offline(ctx context.Context, wait time.Duration) {
	after := time.After(wait)
	for {
		select {
		case <-ctx.Done():
			return
		case <-after:
			return
		case call := <-b.sip.Incoming():
			b.reject(call, statusNoService)
		}
	}
}

// Serve handles calls until ctx ends or the modem is lost.
func (b *Bridge) Serve(ctx context.Context, m modem.Modem) error {
	b.setModem(m)
	defer b.setModem(nil)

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

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, open := <-m.Events():
			if !open {
				return errLost
			}
			b.log.Info("modem event", zap.String("type", string(event.Type)), zap.String("line", event.Line))
			switch {
			case done != nil:
				select {
				case events <- event:
				default:
					b.log.Warn("line event dropped", zap.String("line", event.Line))
				}
			case event.Type == modem.EventRinging && b.config.GSM:
				b.log.Warn("GSM calls are not bridged: their audio is not supported")
			case event.Type == modem.EventRinging:
				start(func(ctx context.Context, s *session) { s.fromLine(ctx) })
			}
		case call := <-b.sip.Incoming():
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
				b.log.Info("line busy", zap.String("number", call.Number()))
				b.reject(call, statusBusy)
			default:
				start(func(ctx context.Context, s *session) { s.toLine(ctx, call) })
			}
		case <-done:
			done = nil
			b.log.Debug("line idle")
		}
	}
}

// reject refuses a SIP call with the given status, logging any failure.
func (b *Bridge) reject(call sip.Call, status int) {
	b.log.Info("call refused", zap.String("number", call.Number()), zap.Int("status", status))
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
