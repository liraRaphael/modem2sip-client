/*
File: at_gsm.go
Description: Implements the AT commands specific to GSM modems: PIN, signal and network
queries, caller ID and voice call control.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATGsm adds the commands of GSM modems (3GPP TS 27.007). Queries return the
// modem response as is.
type ATGsm interface {
	ATGeneric

	// PINStatus tells whether the SIM is waiting for a PIN.
	PINStatus() (string, error)

	// EnterPIN unlocks the SIM; the PIN is never included in errors.
	EnterPIN(pin string) error

	// SignalQuality returns the received signal strength and error rate.
	SignalQuality() (string, error)

	// NetworkRegistration returns the network registration state.
	NetworkRegistration() (string, error)

	// Operator returns the current network operator.
	Operator() (string, error)

	// SetCallerID turns caller ID reporting on or off.
	SetCallerID(enabled bool) error

	// SendSMS sends a text message to number.
	SendSMS(number, text string) error
}

// gsm implements ATGsm.
type gsm struct {
	generic
}

// NewATGsm returns the GSM command set for m.
func NewATGsm(m modem.Modem) ATGsm {
	return &gsm{generic{modem: m}}
}

// Dial places a voice call: without the ";" a GSM modem starts a data call.
func (g *gsm) Dial(number string) error { return g.dial(context.Background(), number, ";") }

// DialContext is Dial that canceling ctx aborts.
func (g *gsm) DialContext(ctx context.Context, number string) error {
	return g.dial(ctx, number, ";")
}

// Hangup uses AT+CHUP, as ATH does not end voice calls on every GSM modem.
func (g *gsm) Hangup() error { return g.run("AT+CHUP") }

// PINStatus sends AT+CPIN?.
func (g *gsm) PINStatus() (string, error) { return g.Send("AT+CPIN?") }

// SignalQuality sends AT+CSQ.
func (g *gsm) SignalQuality() (string, error) { return g.Send("AT+CSQ") }

// NetworkRegistration sends AT+CREG?.
func (g *gsm) NetworkRegistration() (string, error) { return g.Send("AT+CREG?") }

// Operator sends AT+COPS?.
func (g *gsm) Operator() (string, error) { return g.Send("AT+COPS?") }

// EnterPIN sends AT+CPIN with pin, which must contain only digits.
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

// SetCallerID sends AT+CLIP.
func (g *gsm) SetCallerID(enabled bool) error {
	return g.setting(fmt.Sprintf("AT+CLIP=%d", flag(enabled)), "AT+CLIP=?")
}
