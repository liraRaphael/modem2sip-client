/*
File: voice.go
Description: Implements the voice mode commands of fixed line modems (line selection, tones
and audio streams) and SMS sending on GSM modems.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// Line selections of AT+VLS.
const (
	LineOff = 0 // on-hook
	LineOn  = 1 // off-hook, audio from and to the phone line
)

// ATVoice carries the voice of a call on a modem in voice mode (AT+FCLASS=8).
type ATVoice interface {
	// SelectLine connects the modem audio according to label, such as LineOn.
	SelectLine(label int) error
	// SendTones plays DTMF keys or "!" (hook flash) on the line.
	SendTones(tones string) error
	Receive(ctx context.Context) (modem.VoiceStream, error)  // AT+VRX
	Transmit(ctx context.Context) (modem.VoiceStream, error) // AT+VTX
	Duplex(ctx context.Context) (modem.VoiceStream, error)   // AT+VTR
}

// SelectLine sends AT+VLS.
func (f *fixedLine) SelectLine(label int) error {
	return f.voiceSetting(fmt.Sprintf("AT+VLS=%d", label), "AT+VLS=?")
}

// SendTones sends AT+VTS with each tone separated by a comma.
func (f *fixedLine) SendTones(tones string) error {
	if tones == "" || strings.Trim(tones, "0123456789*#ABCD!") != "" {
		return fmt.Errorf("invalid tones %q", tones)
	}
	return f.voiceDo(func() error {
		return f.run("AT+VTS=" + strings.Join(strings.Split(tones, ""), ","))
	})
}

// trackedStream is a voice stream that tells its fixed line when it ends. Leaving
// voice data returns the modem to command mode, so voice class is set again before
// the next voice command.
type trackedStream struct {
	modem.VoiceStream
	line *fixedLine
}

// Close ends the stream and marks voice class as needing to be set again.
func (s *trackedStream) Close() error {
	err := s.VoiceStream.Close()
	s.line.setVoiceClass(false)
	return err
}

// Receive starts a stream that reads the line audio.
func (f *fixedLine) Receive(ctx context.Context) (modem.VoiceStream, error) {
	return f.stream(ctx, "AT+VRX")
}

// Transmit starts a stream that writes audio to the line.
func (f *fixedLine) Transmit(ctx context.Context) (modem.VoiceStream, error) {
	return f.stream(ctx, "AT+VTX")
}

// Duplex starts a stream that both reads and writes line audio.
func (f *fixedLine) Duplex(ctx context.Context) (modem.VoiceStream, error) {
	return f.stream(ctx, "AT+VTR")
}

// stream starts voice data with the given command.
func (f *fixedLine) stream(ctx context.Context, command string) (modem.VoiceStream, error) {
	zap.L().Named("at").Info("starting voice stream",
		zap.String("command", command),
		zap.String("raw_command", command))
	if err := f.ensureVoiceClass(); err != nil {
		return nil, err
	}
	s, err := f.modem.StartVoice(ctx, []byte(command))
	// A refusal may mean the modem left voice class: set it again and retry once.
	if err != nil && ctx.Err() == nil && !errors.Is(err, modem.ErrClosed) && !errors.Is(err, modem.ErrVoiceActive) {
		f.setVoiceClass(false)
		if f.ensureVoiceClass() == nil {
			s, err = f.modem.StartVoice(ctx, []byte(command))
		}
	}
	if err != nil {
		return nil, err
	}
	return &trackedStream{VoiceStream: s, line: f}, nil
}

// SendSMS sends a text message in text mode (3GPP TS 27.005).
func (g *gsm) SendSMS(number, text string) error {
	number = strings.TrimSpace(number)
	if number == "" || strings.Trim(number, "0123456789+") != "" {
		return fmt.Errorf("invalid phone number %q", number)
	}
	if text == "" || strings.ContainsAny(text, "\x1a\x1b") {
		return errors.New("invalid message text")
	}
	if err := g.run("AT+CMGF=1"); err != nil {
		return err
	}
	response, err := g.modem.SendPrompt(context.Background(), []byte(`AT+CMGS="`+number+`"`), []byte(text))
	if err != nil {
		return fmt.Errorf("send SMS: %w", err)
	}
	if !strings.HasSuffix(response, "OK") {
		return fmt.Errorf("send SMS: modem answered %q", response)
	}
	return nil
}
