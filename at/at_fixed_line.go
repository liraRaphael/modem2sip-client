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
	"sync"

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

	mu         sync.Mutex
	voiceClass bool // the modem is known to be in voice class (AT+FCLASS=8)
}

// NewATFixedLine returns the fixed line command set for m.
func NewATFixedLine(m modem.Modem) ATFixedLine {
	return &fixedLine{generic: generic{modem: m}}
}

// setVoiceClass records whether the modem is in voice class.
func (f *fixedLine) setVoiceClass(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voiceClass = on
}

// inVoiceClass reports whether the modem is known to be in voice class.
func (f *fixedLine) inVoiceClass() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.voiceClass
}

// ensureVoiceClass sets voice class when the modem is not known to be in it.
func (f *fixedLine) ensureVoiceClass() error {
	if f.inVoiceClass() {
		return nil
	}
	return f.SetVoiceMode()
}

// voiceDo runs a command that needs voice class. If it fails, the modem may have
// left voice class without this program knowing (for example after an ATZ sent
// through the API), so voice class is set again and the command is retried once.
func (f *fixedLine) voiceDo(command func() error) error {
	if err := f.ensureVoiceClass(); err != nil {
		return err
	}
	err := command()
	if err == nil {
		return nil
	}
	f.setVoiceClass(false)
	if modeErr := f.ensureVoiceClass(); modeErr != nil {
		return err
	}
	return command()
}

// voiceSetting is setting for a command that needs voice class.
func (f *fixedLine) voiceSetting(command, query string) error {
	return f.voiceDo(func() error { return f.setting(command, query) })
}

// SetVoiceMode sends AT+FCLASS=8 and remembers that the modem is in voice class.
func (f *fixedLine) SetVoiceMode() error {
	if err := f.setting("AT+FCLASS=8", "AT+FCLASS=?"); err != nil {
		f.setVoiceClass(false)
		return err
	}
	f.setVoiceClass(true)
	return nil
}

// Reset sends ATZ, which leaves voice class; the next voice command sets it again.
func (f *fixedLine) Reset() error {
	f.setVoiceClass(false)
	return f.generic.Reset()
}

// SupportedVoiceCodecs sends AT+VSM=? and returns the response as is.
func (f *fixedLine) SupportedVoiceCodecs() (string, error) {
	var response string
	err := f.voiceDo(func() error {
		var err error
		response, err = f.Send("AT+VSM=?")
		return err
	})
	return response, err
}

// SetVoiceCodec sends AT+VSM; codec is the modem compression method number.
func (f *fixedLine) SetVoiceCodec(codec, sampleRate int) error {
	return f.voiceSetting(fmt.Sprintf("AT+VSM=%d,%d", codec, sampleRate), "AT+VSM=?")
}

// SetCallerID sends AT+VCID.
func (f *fixedLine) SetCallerID(enabled bool) error {
	return f.voiceSetting(fmt.Sprintf("AT+VCID=%d", flag(enabled)), "AT+VCID=?")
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
	return f.voiceSetting(fmt.Sprintf("AT+VSD=%d,%d", sensitivity, interval), "AT+VSD=?")
}

// SetRxGain sends AT+VGR.
func (f *fixedLine) SetRxGain(gain int) error {
	if gain < 0 || gain > 255 {
		return fmt.Errorf("invalid receive gain %d", gain)
	}
	return f.voiceSetting(fmt.Sprintf("AT+VGR=%d", gain), "AT+VGR=?")
}

// SetTxGain sends AT+VGT.
func (f *fixedLine) SetTxGain(gain int) error {
	if gain < 0 || gain > 255 {
		return fmt.Errorf("invalid transmit gain %d", gain)
	}
	return f.voiceSetting(fmt.Sprintf("AT+VGT=%d", gain), "AT+VGT=?")
}

// SetDTMFDuration sends AT+VTD.
func (f *fixedLine) SetDTMFDuration(duration int) error {
	if duration < 0 || duration > 255 {
		return fmt.Errorf("invalid DTMF duration %d", duration)
	}
	return f.voiceSetting(fmt.Sprintf("AT+VTD=%d", duration), "AT+VTD=?")
}
