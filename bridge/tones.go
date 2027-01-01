/*
File: tones.go
Description: The progress tones played to the caller, dial tone and busy tone, written in real time to the line or to the SIP call.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"io"
	"time"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/filter"
	"github.com/liraRaphael/modem2sip-client/sip"
	"github.com/liraRaphael/modem2sip-client/tone"
)

// frameDuration is the time of one block of audio.
const frameDuration = 20 * time.Millisecond

// frameSamples is the number of samples of a block at the call sample rate.
const frameSamples = filter.SampleRate * int(frameDuration/time.Millisecond) / 1000

// ToneConfig sets the progress tones, built as cadences of notes: the MIDI
// number of A4 is 69, and the durations are in beats.
type ToneConfig struct {
	ReferenceHz float64       // frequency of A4
	Tempo       float64       // beats per minute
	Level       float64       // peak amplitude
	DialOn      float64       // beats of dial tone
	DialOff     float64       // beats of silence after the dial tone
	BusyOn      float64       // beats of busy tone
	BusyOff     float64       // beats of silence after the busy tone
	BusyFor     time.Duration // how long the busy tone plays before the call ends
}

// synth returns the synthesizer of the tones, at the sample rate of the calls.
func (c ToneConfig) synth() tone.Synth {
	return tone.Synth{Rate: filter.SampleRate, Reference: c.ReferenceHz, Tempo: c.Tempo, Level: c.Level}
}

// dialTone returns a fresh generator of the dial tone.
func (c ToneConfig) dialTone() *tone.Generator {
	return c.synth().Generator(tone.Cadence{Note: tone.A4, On: c.DialOn, Off: c.DialOff})
}

// busyTone returns a fresh generator of the busy tone.
func (c ToneConfig) busyTone() *tone.Generator {
	return c.synth().Generator(tone.Cadence{Note: tone.A4, On: c.BusyOn, Off: c.BusyOff})
}

// playTone writes the tone to w in blocks of 20 ms, in the given format, until
// ctx ends or w fails. Writes to the line do not pace themselves, so the blocks
// are paced here.
func playTone(ctx context.Context, w io.Writer, g *tone.Generator, format filter.Format) error {
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()
	samples := make([]int16, frameSamples)
	for ctx.Err() == nil {
		g.Fill(samples)
		if _, err := w.Write(encode(samples, format)); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}

// busyOnLine plays the busy tone to the caller on the line for the configured
// time. The caller is released afterwards by the session.
func (s *session) busyOnLine(ctx context.Context) {
	stream, err := s.line.Duplex(ctx)
	if err != nil {
		s.log.Warn("could not play the busy tone on the line", zap.Error(err))
		return
	}
	tctx, cancel := context.WithTimeout(ctx, s.config.Tones.BusyFor)
	defer cancel()
	if err := playTone(tctx, stream, s.config.Tones.busyTone(), s.config.Format); err != nil {
		s.log.Debug("busy tone on the line stopped",
			zap.Error(err),
			zap.String("raw_reason", err.Error()))
	}
	if err := stream.Close(); err != nil {
		s.log.Warn("could not close the voice stream", zap.Error(err))
	}
}

// busyToCall plays the busy tone to an answered SIP call for the configured
// time. The call is hung up by the session afterwards.
func (s *session) busyToCall(ctx context.Context, call sip.Call) {
	tctx, cancel := context.WithTimeout(ctx, s.config.Tones.BusyFor)
	defer cancel()
	if err := playTone(tctx, call, s.config.Tones.busyTone(), filter.PCM16); err != nil {
		s.log.Debug("busy tone to Asterisk stopped",
			zap.Error(err),
			zap.String("raw_reason", err.Error()))
	}
}
