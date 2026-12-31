// Package at sends AT commands to a modem: ATGeneric holds what both kinds of
// line share, ATGsm and ATFixedLine add their own commands.
package at

import (
	"errors"
	"fmt"
	"strings"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// ATGeneric is the set of commands shared by GSM and fixed line (FXO) modems.
// A command fails when the modem does not accept it, and the error carries the
// modem response, such as "BUSY" or "ERROR".
type ATGeneric interface {
	// Send runs any command and returns the modem response.
	Send(command string) (string, error)
	Ping() error
	Reset() error
	SetEcho(enabled bool) error
	Identification() (string, error)
	Dial(number string) error
	Answer() error
	Hangup() error
	SetAutoAnswer(rings int) error // 0 disables it
}

type generic struct {
	modem modem.Modem
}

func NewATGeneric(m modem.Modem) ATGeneric {
	return &generic{modem: m}
}

func (g *generic) Send(command string) (string, error) {
	if command == "" {
		return "", errors.New("AT command cannot be empty")
	}
	response, err := g.modem.SendAT([]byte(command))
	if err != nil {
		return "", fmt.Errorf("%s: %w", command, err)
	}
	// The final result code is the last line.
	result := response[strings.LastIndex(response, "\n")+1:]
	if result != "OK" && result != "VCON" && !strings.HasPrefix(result, "CONNECT") {
		return response, fmt.Errorf("%s: modem answered %q", command, response)
	}
	return response, nil
}

// run is Send for commands where only success matters.
func (g *generic) run(command string) error {
	_, err := g.Send(command)
	return err
}

func (g *generic) Ping() error                     { return g.run("AT") }
func (g *generic) Reset() error                    { return g.run("ATZ") }
func (g *generic) Identification() (string, error) { return g.Send("ATI") }
func (g *generic) Answer() error                   { return g.run("ATA") }
func (g *generic) Hangup() error                   { return g.run("ATH") }

func (g *generic) SetEcho(enabled bool) error {
	return g.run(fmt.Sprintf("ATE%d", flag(enabled)))
}

func (g *generic) Dial(number string) error {
	return g.dial(number, "")
}

// dial accepts only dialable characters, so a number cannot inject commands.
func (g *generic) dial(number, suffix string) error {
	number = strings.TrimSpace(number)
	if number == "" || strings.Trim(number, "0123456789*#+,") != "" {
		return fmt.Errorf("invalid phone number %q", number)
	}
	return g.run("ATD" + number + suffix)
}

func (g *generic) SetAutoAnswer(rings int) error {
	if rings < 0 {
		return errors.New("rings cannot be negative")
	}
	return g.run(fmt.Sprintf("ATS0=%d", rings))
}

func flag(enabled bool) int {
	if enabled {
		return 1
	}
	return 0
}
