/*
File: at_fixed_line.go
Description: Implements the AT commands specific to analog fixed line (FXO) voice modems,
such as voice mode, voice codec selection and caller ID.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"fmt"
	"strings"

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

	// SetCountryCode selects the country the modem is used in, as two hex digits (AT+GCI).
	SetCountryCode(code string) error
	// SetSilenceDetection sets the silence detection of the voice mode (AT+VSD=sds,sdi).
	// sensitivity is the line noise level treated as silence (0-255, 0 keeps the codec default);
	// interval is the continuous silence needed to trigger, in tenths of a second (0-255, 0 disables it).
	SetSilenceDetection(sensitivity, interval int) error
	// SetRxGain sets the gain of the audio received from the line (AT+VGR).
	SetRxGain(gain int) error
	// SetTxGain sets the gain of the audio sent to the line (AT+VGT).
	SetTxGain(gain int) error
	// SetDTMFDuration sets how long the modem takes to detect a DTMF key (AT+VTD).
	SetDTMFDuration(duration int) error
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
func (f *fixedLine) SetVoiceMode() error { return f.setting("AT+FCLASS=8", "AT+FCLASS=?") }

// SupportedVoiceCodecs sends AT+VSM=? and returns the response as is.
func (f *fixedLine) SupportedVoiceCodecs() (string, error) { return f.Send("AT+VSM=?") }

// SetVoiceCodec sends AT+VSM; codec is the modem compression method number.
func (f *fixedLine) SetVoiceCodec(codec, sampleRate int) error {
	return f.setting(fmt.Sprintf("AT+VSM=%d,%d", codec, sampleRate), "AT+VSM=?")
}

// SetCallerID sends AT+VCID.
func (f *fixedLine) SetCallerID(enabled bool) error {
	return f.setting(fmt.Sprintf("AT+VCID=%d", flag(enabled)), "AT+VCID=?")
}

// SetCountryCode sends AT+GCI with the code in upper case, as the modem expects it.
func (f *fixedLine) SetCountryCode(code string) error {
	if len(code) != 2 || strings.Trim(strings.ToUpper(code), "0123456789ABCDEF") != "" {
		return fmt.Errorf("invalid country code %q", code)
	}
	return f.setting("AT+GCI="+strings.ToUpper(code), "AT+GCI=?")
}

// SetSilenceDetection sends AT+VSD=sensitivity,interval.
func (f *fixedLine) SetSilenceDetection(sensitivity, interval int) error {
	if sensitivity < 0 || sensitivity > 255 {
		return fmt.Errorf("invalid silence detection sensitivity %d", sensitivity)
	}
	if interval < 0 || interval > 255 {
		return fmt.Errorf("invalid silence detection interval %d", interval)
	}
	return f.setting(fmt.Sprintf("AT+VSD=%d,%d", sensitivity, interval), "AT+VSD=?")
}

// SetRxGain sends AT+VGR.
func (f *fixedLine) SetRxGain(gain int) error {
	if gain < 0 || gain > 255 {
		return fmt.Errorf("invalid receive gain %d", gain)
	}
	return f.setting(fmt.Sprintf("AT+VGR=%d", gain), "AT+VGR=?")
}

// SetTxGain sends AT+VGT.
func (f *fixedLine) SetTxGain(gain int) error {
	if gain < 0 || gain > 255 {
		return fmt.Errorf("invalid transmit gain %d", gain)
	}
	return f.setting(fmt.Sprintf("AT+VGT=%d", gain), "AT+VGT=?")
}

// SetDTMFDuration sends AT+VTD.
func (f *fixedLine) SetDTMFDuration(duration int) error {
	if duration < 0 || duration > 255 {
		return fmt.Errorf("invalid DTMF duration %d", duration)
	}
	return f.setting(fmt.Sprintf("AT+VTD=%d", duration), "AT+VTD=?")
}
