package at

import (
	"fmt"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATFixedLine adds the commands of analog (FXO) voice modems.
type ATFixedLine interface {
	ATGeneric
	SetVoiceMode() error
	SupportedVoiceCodecs() (string, error)
	SetVoiceCodec(codec, sampleRate int) error
	SetCallerID(enabled bool) error
}

type fixedLine struct {
	generic
}

func NewATFixedLine(m modem.Modem) ATFixedLine {
	return &fixedLine{generic{modem: m}}
}

func (f *fixedLine) SetVoiceMode() error                   { return f.run("AT+FCLASS=8") }
func (f *fixedLine) SupportedVoiceCodecs() (string, error) { return f.Send("AT+VSM=?") }

func (f *fixedLine) SetVoiceCodec(codec, sampleRate int) error {
	return f.run(fmt.Sprintf("AT+VSM=%d,%d", codec, sampleRate))
}

func (f *fixedLine) SetCallerID(enabled bool) error {
	return f.run(fmt.Sprintf("AT+VCID=%d", flag(enabled)))
}
