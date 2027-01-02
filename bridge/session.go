/*
File: session.go
Description: One call session on the phone line: caller ID, dialing in both directions, answering, transferring and releasing.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/at"
	"github.com/liraRaphael/modem2sip-client/modem"
	"github.com/liraRaphael/modem2sip-client/sip"
)

// session is one call on the line.
type session struct {
	*Bridge
	m      modem.Modem
	line   at.ATFixedLine
	events chan modem.Event

	// origin and destination name the recording of the call.
	origin, destination string
}

// callerID joins the fields the modem reports on separate lines.
type callerID struct{ number, name, date, time string }

// add stores the field of a "KEY = value" caller ID line, ignoring unknown keys.
func (c *callerID) add(line string) {
	key, value, _ := strings.Cut(line, "=")
	value = strings.TrimSpace(value)
	// "P" means private and "O" out of area.
	if value == "P" || value == "O" {
		value = ""
	}
	switch strings.TrimSpace(key) {
	case "NMBR":
		c.number = value
	case "NAME":
		c.name = value
	case "DATE":
		c.date = value
	case "TIME":
		c.time = value
	}
}

// waitCallerID waits for the caller ID, sent between the first and the second
// ring. It reports the rings heard so far, the first one included since it
// started the session, and false when the line stops ringing.
func (s *session) waitCallerID(ctx context.Context) (callerID, int, bool) {
	var id callerID
	rings := 1
	ring := time.NewTimer(s.config.RingTimeout)
	defer ring.Stop()
	wait := time.After(s.config.CallerIDWait)
	for {
		if id.number != "" && id.name != "" {
			return id, rings, true
		}
		select {
		case <-ctx.Done():
			return id, rings, false
		case <-ring.C:
			return id, rings, false
		case <-wait:
			return id, rings, true
		case event := <-s.events:
			switch event.Type {
			case modem.EventRinging:
				// The caller ID came too late: the call is already ringing again.
				return id, rings + 1, true
			case modem.EventCallerID:
				id.add(event.Line)
			}
		}
	}
}

// waitRings holds the call until the line has rung AnswerAfterRings times, so
// that other phones on the line can answer first. It reports false when the
// line stops ringing before that.
func (s *session) waitRings(ctx context.Context, rings int) bool {
	for ; rings < s.config.AnswerAfterRings; rings++ {
		timer := time.NewTimer(s.config.RingTimeout)
		ringing := false
		for !ringing {
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
				s.log.Info("caller gave up while the line rang", zap.Int("rings", rings))
				return false
			case event := <-s.events:
				ringing = event.Type == modem.EventRinging
			}
		}
		timer.Stop()
	}
	return true
}

// ignoreRings waits for the line to stop ringing, so that a call which failed
// is not tried again on each ring.
func (s *session) ignoreRings(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.config.RingTimeout):
			return
		case <-s.events:
		}
	}
}

// fromLine calls Asterisk for a call ringing on the line.
func (s *session) fromLine(ctx context.Context) {
	id, rings, ringing := s.waitCallerID(ctx)
	if !ringing {
		s.log.Info("caller gave up before the call was placed")
		return
	}
	s.log.Info("call received from line",
		zap.String("entity", "line_call"),
		zap.String("caller_id", id.number),
		zap.String("caller_name", id.name),
		zap.String("caller_date", id.date),
		zap.String("caller_time", id.time),
		zap.String("extension", s.config.Extension))
	s.origin = id.number

	if !s.waitRings(ctx, rings) {
		return
	}
	if s.config.LineDial {
		s.lineDial(ctx, id)
		return
	}
	s.destination = s.config.Extension

	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	early := make(chan sip.Call, 1)
	options := sip.DialOptions{CallerID: id.number, CallerName: id.name}
	if s.config.EarlyMedia {
		options.OnEarlyMedia = func(call sip.Call) { early <- call }
	}
	type outcome struct {
		call sip.Call
		err  error
	}
	result := make(chan outcome, 1)
	go func() {
		call, err := s.sip.Dial(dialCtx, s.config.Extension, options)
		result <- outcome{call, err}
	}()

	var media *audio // set once the line is answered
	ring := time.NewTimer(s.config.RingTimeout)
	defer ring.Stop()
	for {
		var lineEnded <-chan string // only while playing early media
		if media != nil {
			lineEnded = media.ended
		}
		select {
		case reason := <-lineEnded:
			s.log.Info("caller gave up", zap.String("reason", reason))
			cancel()
		case <-ring.C:
			if media == nil {
				s.log.Info("caller gave up")
				cancel()
			}
		case event := <-s.events:
			if event.Type == modem.EventRinging {
				ring.Reset(s.config.RingTimeout)
			}
		case call := <-early:
			s.log.Info("answering the line to play early media")
			var err error
			if media, err = s.answer(ctx, call); err != nil {
				s.log.Warn("could not answer the line", zap.Error(err))
				cancel()
			}
		case r := <-result:
			if r.err != nil {
				s.log.Info("Asterisk call failed", zap.Error(r.err))
				if media != nil {
					media.stop()
					s.release()
				} else if dialCtx.Err() == nil {
					s.ignoreRings(ctx)
				}
				return
			}
			if ctx.Err() != nil || dialCtx.Err() != nil {
				s.hangup(r.call)
				return
			}
			if media == nil {
				var err error
				if media, err = s.answer(ctx, r.call); err != nil {
					s.log.Warn("could not answer the line", zap.Error(err))
					s.hangup(r.call)
					return
				}
			}
			s.talk(ctx, r.call, media)
			return
		}
	}
}

// toLine dials on the line the number Asterisk called.
func (s *session) toLine(ctx context.Context, call sip.Call) {
	number := call.Number()
	s.log.Info("call initiated to line",
		zap.String("entity", "sip_call"),
		zap.String("destination", number),
		zap.String("caller_id", call.CallerID()))
	s.origin, s.destination = call.CallerID(), number
	s.placeOnLine(ctx, call, number, false)
}

// placeOnLine dials number on the line and joins it to the SIP call. An
// unanswered SIP call is answered once the line is dialed. An answered one, as
// with the IVR, hears the busy tone when the line cannot be dialed. As in the
// pstnxsip project, the number is dialed in command mode first; then DialDelay
// passes, and the voice settings and the line are taken. It logs how long
// dialing, waiting and taking the line took, which shows a modem that does not
// answer the dial command until its timeout.
func (s *session) placeOnLine(ctx context.Context, call sip.Call, number string, answered bool) {
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		select {
		case <-call.Done():
			s.log.Info("call canceled while dialing")
			cancel()
		case <-dialCtx.Done():
		}
	}()

	started := time.Now()
	err := s.line.DialCommand(dialCtx, number)
	if err == nil {
		err = s.waitDialDelay(dialCtx)
	}
	if err == nil {
		s.configureVoice()
		err = s.line.SelectLine(at.LineOn)
	}
	s.log.Info("line dial returned",
		zap.String("entity", "line_call"),
		zap.Duration("duration", time.Since(started)),
		zap.Bool("ok", err == nil))
	cancel()
	<-watching
	select {
	case <-call.Done():
		s.release()
		return
	default:
	}
	if err != nil {
		s.log.Error("dialing on line failed",
			zap.String("destination", number),
			zap.String("raw_destination", number),
			zap.Error(err),
			zap.String("entity", "line_call"))
		s.release()
		if answered {
			s.busyToCall(ctx, call)
			s.hangup(call)
		} else {
			s.reject(call, statusFor(err))
		}
		return
	}
	// An analog line does not tell when the other side answers.
	if !answered {
		if err := call.Answer(); err != nil {
			s.log.Warn("SIP answer failed", zap.Error(err))
			s.release()
			return
		}
	}
	media, err := s.startAudio(ctx, call)
	if err != nil {
		s.log.Warn("could not start the audio", zap.Error(err))
		s.release()
		s.hangup(call)
		return
	}
	s.talk(ctx, call, media)
}

// offHook configures the voice mode and takes the line. A setting the modem
// refuses is logged and the call goes on.
func (s *session) offHook() error {
	s.configureVoice()
	return s.line.SelectLine(at.LineOn)
}

// configureVoice sends the voice settings of the modem, when VoiceSetup is set.
// A setting the modem refuses is logged and the call goes on.
func (s *session) configureVoice() {
	if s.config.VoiceSetup != nil {
		if err := s.config.VoiceSetup(s.line); err != nil {
			s.log.Warn("voice setup failed", zap.Error(err), zap.String("entity", "modem"))
		}
	}
}

// waitDialDelay waits DialDelay after the number is dialed, before the voice
// settings and the line. It returns at once when DialDelay is zero, and fails
// when ctx ends first.
func (s *session) waitDialDelay(ctx context.Context) error {
	if s.config.DialDelay <= 0 {
		return nil
	}
	timer := time.NewTimer(s.config.DialDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// answer picks up the ringing line and starts the audio.
func (s *session) answer(ctx context.Context, call sip.Call) (*audio, error) {
	if err := s.offHook(); err != nil {
		return nil, err
	}
	media, err := s.startAudio(ctx, call)
	if err != nil {
		s.release()
		return nil, err
	}
	return media, nil
}

// talk runs an answered call until either side ends it, the line hangs up or
// the maximum duration passes, then releases both.
func (s *session) talk(ctx context.Context, call sip.Call, media *audio) {
	started := time.Now()
	reason := "unknown"
	s.log.Info("call connected")
	defer func() {
		// Ending the SIP call first unblocks the audio sent to the line.
		s.hangup(call)
		media.stop()
		s.release()
		s.log.Info("call finished",
			zap.String("reason", reason),
			zap.Duration("duration", time.Since(started)),
			zap.String("number", call.Number()))
	}()

	var limit <-chan time.Time
	if s.config.MaxDuration > 0 {
		timer := time.NewTimer(s.config.MaxDuration)
		defer timer.Stop()
		limit = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			reason = "application context canceled"
			return
		case <-call.Done():
			reason = "Asterisk hung up"
			s.log.Info("remote call hangup received",
				zap.String("entity", "sip_call"),
				zap.String("number", call.Number()),
				zap.String("raw_number", call.Number()))
			return
		case lineReason := <-media.ended:
			reason = lineReason
			s.log.Info("line hangup detected",
				zap.String("entity", "line_call"),
				zap.String("reason", lineReason),
				zap.String("number", call.Number()),
				zap.String("raw_number", call.Number()))
			return
		case event := <-s.events:
			if event.Line == "NO CARRIER" {
				reason = event.Line
				s.log.Info("line hangup detected",
					zap.String("entity", "line_call"),
					zap.String("reason", event.Line),
					zap.String("number", call.Number()),
					zap.String("raw_number", call.Number()))
				return
			}
		case number := <-call.Transfers():
			reason = "SIP transfer"
			media.stop()
			s.transfer(ctx, number)
			return
		case <-limit:
			reason = "maximum duration"
			s.log.Info("call reached the maximum duration",
				zap.Duration("maximum", s.config.MaxDuration),
				zap.String("number", call.Number()),
				zap.String("raw_number", call.Number()))
			return
		}
	}
}

// transfer hands the line over to another extension of its PBX: hook flash,
// number, hang up.
func (s *session) transfer(ctx context.Context, number string) {
	s.log.Info("line transfer initiated",
		zap.String("entity", "line_call"),
		zap.String("destination", number),
		zap.String("raw_destination", number))
	for _, tones := range []string{"!", number} {
		if err := s.line.SendTones(tones); err != nil {
			s.log.Warn("transfer failed", zap.Error(err))
			return
		}
	}
	select {
	case <-time.After(flashSettle):
	case <-ctx.Done():
	}
}

// release puts the line back on-hook.
func (s *session) release() {
	if err := s.line.SelectLine(at.LineOff); err != nil {
		s.log.Warn("could not deselect the line", zap.Error(err))
	}
	if err := s.line.Hangup(); err != nil {
		s.log.Warn("could not hang up the line", zap.Error(err))
	}
}

// hangup ends the SIP call, waiting at most 10 seconds.
func (s *session) hangup(call sip.Call) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := call.Hangup(ctx); err != nil {
		s.log.Warn("SIP hang up failed", zap.Error(err))
	}
}
