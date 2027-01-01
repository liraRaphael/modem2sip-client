/*
File: at.go
Description: Defines the AT command set shared by every modem type and implements it:
sending a command, checking its final result code and the basic call commands.
Authors: liraRaphael and Claude (AI)
*/

// Package at sends AT commands to a modem: ATGeneric holds what both kinds of
// line share, ATGsm and ATFixedLine add their own commands.
package at

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATGeneric is the set of commands shared by GSM and fixed line (FXO) modems.
// A command fails when the modem does not accept it, and the error carries the
// modem response, such as "BUSY" or "ERROR".
type ATGeneric interface {
	// Send runs any command and returns the modem response.
	Send(command string) (string, error)

	// Ping checks that the modem is answering.
	Ping() error

	// Reset restores the modem stored profile (ATZ).
	Reset() error

	// SetEcho turns the command echo on or off.
	SetEcho(enabled bool) error

	// Identification returns the modem identification (ATI).
	Identification() (string, error)

	// Dial calls number, which may only hold dialable characters.
	Dial(number string) error
	// DialContext is Dial that canceling ctx aborts.
	DialContext(ctx context.Context, number string) error

	// Answer picks up an incoming call.
	Answer() error

	// Hangup ends the current call.
	Hangup() error

	// SetAutoAnswer makes the modem answer after the given number of rings.
	SetAutoAnswer(rings int) error // 0 disables it
}

// generic implements ATGeneric on top of a modem connection.
type generic struct {
	modem modem.Modem

	mu         sync.Mutex
	voiceClass bool // the modem is known to be in voice class (AT+FCLASS=8)
}

// NewATGeneric returns the common command set for m.
func NewATGeneric(m modem.Modem) ATGeneric {
	return &generic{modem: m}
}

// Send runs command and returns the response. It fails if the final result
// code is not a success one.
func (g *generic) Send(command string) (string, error) {
	return g.sendContext(context.Background(), command)
}

// sendContext is Send that canceling ctx aborts.
func (g *generic) sendContext(ctx context.Context, command string) (string, error) {
	if command == "" {
		return "", errors.New("AT command cannot be empty")
	}
	response, err := g.modem.SendATContext(ctx, []byte(command))
	if err != nil {
		// A command refused before it reached the modem changes nothing. Any other
		// failure may have left the modem in another class.
		if !errors.Is(err, modem.ErrVoiceActive) && !errors.Is(err, modem.ErrClosed) {
			g.trackClass(command, false)
		}
		return "", fmt.Errorf("%s: %w", command, err)
	}
	commandForLog := command
	upperCommand := strings.ToUpper(command)
	if strings.Contains(upperCommand, "+CPIN=") ||
		strings.Contains(upperCommand, "+CMGS=") ||
		strings.HasPrefix(upperCommand, "ATD") ||
		upperCommand == "ATA" {
		commandForLog = "[redacted]"
	}
	zap.L().Named("at").Debug("AT command completed",
		zap.String("entity", "modem"),
		zap.String("command", commandForLog))
	// The final result code is the last line.
	result := response[strings.LastIndex(response, "\n")+1:]
	ok := result == "OK" || result == "VCON" || strings.HasPrefix(result, "CONNECT")
	g.trackClass(command, ok)
	if !ok {
		return response, fmt.Errorf("%s: modem answered %q", command, response)
	}
	return response, nil
}

// run is Send for commands where only success matters.
func (g *generic) run(command string) error {
	_, err := g.Send(command)
	return err
}

// setting is run for commands that set a value. When the modem rejects it, the
// error also carries the values the modem supports, asked with query (the same
// command with "?" in place of the value, such as "AT+VGR=?").
func (g *generic) setting(command, query string) error {
	_, err := g.Send(command)
	if err == nil {
		return nil
	}
	supported, queryErr := g.Send(query)
	if queryErr != nil {
		return err
	}
	return fmt.Errorf("%w; supported values: %s", err, strings.Join(strings.Fields(supported), " "))
}

// trackClass follows every command that changes the modem class: AT+FCLASS, and
// ATZ or AT&F, which restore a stored profile. ok tells whether it succeeded.
func (g *generic) trackClass(command string, ok bool) {
	upper := strings.ToUpper(strings.ReplaceAll(command, " ", ""))
	_, class, sets := strings.Cut(upper, "+FCLASS=")
	switch {
	case sets && class != "?":
		g.setVoiceClass(ok && class == "8")
	case strings.HasPrefix(upper, "ATZ"), strings.Contains(upper, "&F"):
		g.setVoiceClass(false)
	}
}

// setVoiceClass records whether the modem is in voice class.
func (g *generic) setVoiceClass(on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.voiceClass = on
}

// inVoiceClass reports whether the modem is known to be in voice class.
func (g *generic) inVoiceClass() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.voiceClass
}

// enterVoiceClass sends AT+FCLASS=8.
func (g *generic) enterVoiceClass() error {
	return g.setting("AT+FCLASS=8", "AT+FCLASS=?")
}

// ensureVoiceClass sets voice class when the modem is not known to be in it.
func (g *generic) ensureVoiceClass() error {
	if g.inVoiceClass() {
		return nil
	}
	return g.enterVoiceClass()
}

// voiceDo runs a command that needs voice class. If it fails, the modem may have
// left voice class without this program knowing, so voice class is set again and
// the command is retried once.
func (g *generic) voiceDo(command func() error) error {
	if err := g.ensureVoiceClass(); err != nil {
		return err
	}
	err := command()
	if err == nil {
		return nil
	}
	g.setVoiceClass(false)
	if modeErr := g.ensureVoiceClass(); modeErr != nil {
		return err
	}
	return command()
}

// voiceSetting is setting for a command that needs voice class. When the setting
// and its query are both refused, the modem has most likely left voice class (the
// query also needs it), so voice class is set again and the setting retried once.
// A setting refused alone is an invalid value, and is reported with the supported values.
func (g *generic) voiceSetting(command, query string) error {
	if err := g.ensureVoiceClass(); err != nil {
		return err
	}
	_, err := g.Send(command)
	if err == nil {
		return nil
	}
	supported, queryErr := g.Send(query)
	if queryErr == nil {
		return fmt.Errorf("%w; supported values: %s", err, strings.Join(strings.Fields(supported), " "))
	}
	g.setVoiceClass(false)
	if modeErr := g.ensureVoiceClass(); modeErr != nil {
		return err
	}
	return g.setting(command, query)
}

// Ping sends a bare AT.
func (g *generic) Ping() error { return g.run("AT") }

// Reset sends ATZ.
func (g *generic) Reset() error { return g.run("ATZ") }

// Identification sends ATI.
func (g *generic) Identification() (string, error) { return g.Send("ATI") }

// Answer sends ATA.
func (g *generic) Answer() error { return g.run("ATA") }

// Hangup sends ATH.
func (g *generic) Hangup() error { return g.run("ATH") }

// SetEcho sends ATE1 or ATE0.
func (g *generic) SetEcho(enabled bool) error {
	return g.setting(fmt.Sprintf("ATE%d", flag(enabled)), "ATE=?")
}

// Dial sends ATD with number.
func (g *generic) Dial(number string) error {
	return g.dial(context.Background(), number, "")
}

// DialContext is Dial that canceling ctx aborts.
func (g *generic) DialContext(ctx context.Context, number string) error {
	return g.dial(ctx, number, "")
}

// dial accepts only dialable characters, so a number cannot inject commands.
func (g *generic) dial(ctx context.Context, number, suffix string) error {
	number = strings.TrimSpace(number)
	if number == "" || strings.Trim(number, "0123456789*#+,") != "" {
		return fmt.Errorf("invalid phone number %q", number)
	}
	_, err := g.sendContext(ctx, "ATD"+number+suffix)
	return err
}

// SetAutoAnswer sets register S0; 0 disables auto answer and negative values
// are rejected.
func (g *generic) SetAutoAnswer(rings int) error {
	if rings < 0 {
		return errors.New("rings cannot be negative")
	}
	return g.setting(fmt.Sprintf("ATS0=%d", rings), "ATS0=?")
}

// flag converts a boolean to the 1 or 0 used by AT commands.
func flag(enabled bool) int {
	if enabled {
		return 1
	}
	return 0
}
