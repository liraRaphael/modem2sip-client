/*
File: dial.go
Description: Dialing by keys: the IVR, where a call from Asterisk asks for the number to dial on the line, and line dial, where a caller on the line dials an extension of Asterisk. Both play dial tone and collect keys.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/at"
	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

var (
	errHungUp     = errors.New("the other side hung up")
	errKeyTimeout = errors.New("no key pressed in time")
)

// ivr answers a call from Asterisk, plays dial tone, collects the digits up to
// the terminator and dials them on the line, when they are in range.
func (s *session) ivr(ctx context.Context, call sip.Call) {
	s.log.Info("IVR session started",
		zap.String("entity", "ivr_call"),
		zap.String("caller_id", call.CallerID()))
	s.origin = call.CallerID()
	if err := call.Answer(); err != nil {
		s.log.Warn("SIP answer failed", zap.Error(err))
		return
	}

	toneCtx, stopTone := context.WithCancel(ctx)
	toneDone := make(chan struct{})
	go func() {
		defer close(toneDone)
		if err := playTone(toneCtx, call, s.config.Tones.dialTone(), filter.PCM16); err != nil {
			s.log.Debug("dial tone to Asterisk stopped", zap.Error(err))
		}
	}()
	digits, err := readDigits(ctx, call.DTMF(), call.Done(), s.config.IVRTimeout, s.config.IVRMaxDigits, s.config.IVRTerminator)
	stopTone()
	<-toneDone
	if err != nil {
		s.log.Info("IVR ended without a number", zap.Error(err))
		s.hangup(call)
		return
	}

	if !inRange(digits, s.config.IVRMin, s.config.IVRMax) {
		s.log.Warn("IVR number out of range",
			zap.Int("digits_count", len(digits)),
			zap.Int("min", s.config.IVRMin), zap.Int("max", s.config.IVRMax))
		s.busyToCall(ctx, call)
		s.hangup(call)
		return
	}
	s.log.Info("IVR destination accepted",
		zap.String("entity", "ivr_call"),
		zap.String("destination", digits),
		zap.String("raw_digits", digits))
	s.destination = digits
	s.placeOnLine(ctx, call, digits, true)
}

// readDigits collects keys until count of them are read or the terminator
// arrives, which is not part of the result. A zero terminator is never
// matched. It fails when no key comes within wait, when ended is closed, or
// when ctx ends.
func readDigits(ctx context.Context, keys <-chan byte, ended <-chan struct{}, wait time.Duration, count int, terminator byte) (string, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var digits []byte
	for len(digits) < count {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ended:
			return "", errHungUp
		case <-timer.C:
			return "", errKeyTimeout
		case key := <-keys:
			zap.L().Named("bridge").Debug("DTMF key collected",
				zap.String("entity", "ivr_call"),
				zap.Bool("terminator", terminator != 0 && key == terminator),
				zap.Uint8("raw_key", key),
				zap.String("raw_digit", string(key)))
			if terminator != 0 && key == terminator {
				return string(digits), nil
			}
			digits = append(digits, key)
			timer.Reset(wait)
		}
	}
	return string(digits), nil
}

// inRange reports whether digits is a number between low and high. Anything
// that is not a number of up to 18 digits is out of range.
func inRange(digits string, low, high int) bool {
	if digits == "" || len(digits) > 18 || !allDigits(digits) {
		return false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return err == nil && n >= int64(low) && n <= int64(high)
}

// allDigits reports whether s is made of decimal digits only.
func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// lineDial answers the line, plays dial tone and calls the extension the
// caller dials. A failed call gets the busy tone on the line.
func (s *session) lineDial(ctx context.Context, id callerID) {
	if err := s.line.SelectLine(at.LineOn); err != nil {
		s.log.Warn("could not answer the line", zap.Error(err))
		s.release()
		return
	}
	digits, err := s.collectOnLine(ctx)
	if err != nil {
		s.log.Info("line dial ended without an extension", zap.Error(err))
		s.release()
		return
	}
	if !s.validLineDial(digits) {
		s.log.Warn("line dial destination rejected",
			zap.String("entity", "line_call"),
			zap.Int("digits_count", len(digits)),
			zap.String("prefix", s.config.LineDialPrefix),
			zap.String("raw_digits", digits),
			zap.String("raw_prefix", s.config.LineDialPrefix))
		s.busyOnLine(ctx)
		s.release()
		return
	}
	s.log.Info("line dial destination accepted",
		zap.String("entity", "line_call"),
		zap.String("extension", digits),
		zap.String("raw_digits", digits))
	s.destination = digits

	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		call sip.Call
		err  error
	}
	result := make(chan outcome, 1)
	go func() {
		call, err := s.sip.Dial(dialCtx, digits, sip.DialOptions{CallerID: id.number, CallerName: id.name})
		result <- outcome{call, err}
	}()
	for {
		select {
		case event := <-s.events:
			if event.Line == "NO CARRIER" {
				s.log.Info("caller gave up while the extension was dialed")
				cancel()
			}
		case r := <-result:
			if r.err != nil {
				s.log.Info("Asterisk call failed", zap.Error(r.err))
				if dialCtx.Err() == nil {
					s.busyOnLine(ctx)
				}
				s.release()
				return
			}
			if dialCtx.Err() != nil {
				s.hangup(r.call)
				s.release()
				return
			}
			media, err := s.startAudio(ctx, r.call)
			if err != nil {
				s.log.Warn("could not start the audio", zap.Error(err))
				s.release()
				s.hangup(r.call)
				return
			}
			s.talk(ctx, r.call, media)
			return
		}
	}
}

// validLineDial reports whether the keys pressed on the line are an extension
// of the configured length that starts with the configured prefix.
func (s *session) validLineDial(digits string) bool {
	return len(digits) == s.config.LineDialDigits && strings.HasPrefix(digits, s.config.LineDialPrefix) && allDigits(digits)
}

// collectOnLine plays dial tone to the caller on the line and returns the keys
// pressed, until LineDialDigits are in. It fails when a key does not come within
// LineDialTimeout, when the line hangs up, or when ctx ends.
func (s *session) collectOnLine(ctx context.Context) (string, error) {
	stream, err := s.line.Duplex(ctx)
	if err != nil {
		return "", err
	}
	toneCtx, stopTone := context.WithCancel(ctx)
	toneDone := make(chan struct{})
	go func() {
		defer close(toneDone)
		if err := playTone(toneCtx, stream, s.config.Tones.dialTone(), s.config.Format); err != nil {
			s.log.Debug("dial tone on the line stopped",
				zap.Error(err),
				zap.String("raw_reason", err.Error()))
		}
	}()

	timer := time.NewTimer(s.config.LineDialTimeout)
	defer timer.Stop()
	var digits []byte
	for len(digits) < s.config.LineDialDigits && err == nil {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-timer.C:
			err = errKeyTimeout
		case event := <-stream.Events():
			if event.Type == modem.VoiceDTMF {
				digits = append(digits, event.Digit)
				timer.Reset(s.config.LineDialTimeout)
			}
		case event := <-s.events:
			if event.Line == "NO CARRIER" {
				err = errHungUp
			}
		}
	}
	stopTone()
	<-toneDone
	if closeErr := stream.Close(); closeErr != nil {
		s.log.Warn("could not close the voice stream", zap.Error(closeErr))
	}
	return string(digits), err
}
