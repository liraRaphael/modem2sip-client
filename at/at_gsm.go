package at

import (
	"errors"
	"fmt"
	"strings"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATGsm adds the commands of GSM modems (3GPP TS 27.007). Queries return the
// modem response as is.
type ATGsm interface {
	ATGeneric
	PINStatus() (string, error)
	EnterPIN(pin string) error
	SignalQuality() (string, error)
	NetworkRegistration() (string, error)
	Operator() (string, error)
	SetCallerID(enabled bool) error
}

type gsm struct {
	generic
}

func NewATGsm(m modem.Modem) ATGsm {
	return &gsm{generic{modem: m}}
}

// Dial places a voice call: without the ";" a GSM modem starts a data call.
func (g *gsm) Dial(number string) error { return g.dial(number, ";") }

// Hangup uses AT+CHUP, as ATH does not end voice calls on every GSM modem.
func (g *gsm) Hangup() error { return g.run("AT+CHUP") }

func (g *gsm) PINStatus() (string, error)           { return g.Send("AT+CPIN?") }
func (g *gsm) SignalQuality() (string, error)       { return g.Send("AT+CSQ") }
func (g *gsm) NetworkRegistration() (string, error) { return g.Send("AT+CREG?") }
func (g *gsm) Operator() (string, error)            { return g.Send("AT+COPS?") }

func (g *gsm) EnterPIN(pin string) error {
	if pin == "" || strings.Trim(pin, "0123456789") != "" {
		return errors.New("PIN must contain only digits")
	}
	// Not run: its errors would include the PIN.
	response, err := g.modem.SendAT([]byte(`AT+CPIN="` + pin + `"`))
	if err != nil {
		return fmt.Errorf("enter PIN: %w", err)
	}
	if response != "OK" {
		return fmt.Errorf("enter PIN: modem answered %q", response)
	}
	return nil
}

func (g *gsm) SetCallerID(enabled bool) error {
	return g.run(fmt.Sprintf("AT+CLIP=%d", flag(enabled)))
}
