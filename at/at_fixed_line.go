/*
File: at_fixed_line.go
Description: Implements the AT commands specific to analog fixed line (FXO) voice modems,
such as voice mode, voice codec selection and caller ID.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"fmt"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATFixedLine adds the commands of analog (FXO) voice modems.
type ATFixedLine interface {
	ATGeneric
	ATVoice

	// SetVoiceMode puts the modem in voice class.
	SetVoiceMode() error

	// SupportedVoiceCodecs returns the compression methods the modem offers.
	SupportedVoiceCodecs() (string, error)

	// SetVoiceCodec selects the compression method and sample rate of the audio.
	SetVoiceCodec(codec, sampleRate int) error

	// SetCallerID turns caller ID reporting on or off.
	SetCallerID(enabled bool) error
}

// fixedLine implements ATFixedLine.
type fixedLine struct {
	generic
}

// NewATFixedLine returns the fixed line command set for m.
func NewATFixedLine(m modem.Modem) ATFixedLine {
	return &fixedLine{generic{modem: m}}
}

// SetVoiceMode sends AT+FCLASS=8.
func (f *fixedLine) SetVoiceMode() error { return f.run("AT+FCLASS=8") }

// SupportedVoiceCodecs sends AT+VSM=? and returns the response as is.
func (f *fixedLine) SupportedVoiceCodecs() (string, error) { return f.Send("AT+VSM=?") }

// SetVoiceCodec sends AT+VSM; codec is the modem compression method number.
func (f *fixedLine) SetVoiceCodec(codec, sampleRate int) error {
	return f.run(fmt.Sprintf("AT+VSM=%d,%d", codec, sampleRate))
}

// SetCallerID sends AT+VCID.
func (f *fixedLine) SetCallerID(enabled bool) error {
	return f.run(fmt.Sprintf("AT+VCID=%d", flag(enabled)))
}
