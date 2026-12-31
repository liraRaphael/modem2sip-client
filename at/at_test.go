/*
File: at_test.go
Description: Unit tests of the AT command sets, run against a mock modem.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"context"
	"testing"

	"github.com/liraRaphael/modem2sip-client/modem"
)

// mockModem records the last command and answers it with a fixed response.
type mockModem struct {
	modem.Modem // the methods not used here
	response    string
	command     string
}

// Close does nothing.
func (m *mockModem) Close() error { return nil }

// Events returns a nil channel, as the mock reports no events.
func (m *mockModem) Events() <-chan modem.Event { return nil }

// SendATContext ignores the context and behaves as SendAT.
func (m *mockModem) SendATContext(_ context.Context, cmd []byte) (string, error) {
	return m.SendAT(cmd)
}

// SendAT records cmd and returns the configured response.
func (m *mockModem) SendAT(cmd []byte) (string, error) {
	m.command = string(cmd)
	return m.response, nil
}

// TestCommands verifies the AT string sent by each command.
func TestCommands(t *testing.T) {
	m := &mockModem{response: "OK"}
	fixed, gsm := NewATFixedLine(m), NewATGsm(m)

	tests := []struct {
		run  func() error
		want string
	}{
		{NewATGeneric(m).Reset, "ATZ"},
		{func() error { return fixed.SetEcho(false) }, "ATE0"},
		{func() error { return fixed.Dial(" 123 ") }, "ATD123"},
		{fixed.Hangup, "ATH"},
		{func() error { return fixed.SetVoiceCodec(1, 8000) }, "AT+VSM=1,8000"},
		{func() error { return gsm.Dial("+5511999") }, "ATD+5511999;"},
		{gsm.Hangup, "AT+CHUP"},
		{func() error { return gsm.EnterPIN("1234") }, `AT+CPIN="1234"`},
		{func() error { return gsm.SetCallerID(true) }, "AT+CLIP=1"},
		{func() error { return fixed.SetCountryCode("ae") }, "AT+GCI=AE"},
		{func() error { return fixed.SetSilenceDetection(128, false) }, "AT+VSD=128,0"},
		{func() error { return fixed.SetSilenceDetection(128, true) }, "AT+VSD=128,1"},
		{func() error { return fixed.SetRxGain(128) }, "AT+VGR=128"},
		{func() error { return fixed.SetTxGain(64) }, "AT+VGT=64"},
		{func() error { return fixed.SetDTMFDuration(30) }, "AT+VTD=30"},
	}

	for _, test := range tests {
		if err := test.run(); err != nil || m.command != test.want {
			t.Errorf("sent %q (error %v), expected %q", m.command, err, test.want)
		}
	}
}

// TestResponses verifies which final result codes count as success.
func TestResponses(t *testing.T) {
	tests := map[string]bool{
		"OK":           true,
		"56000\nOK":    true,
		"VCON":         true,
		"CONNECT 9600": true,
		"BUSY":         false,
		"ERROR":        false,
	}

	for response, ok := range tests {
		_, err := NewATGeneric(&mockModem{response: response}).Send("ATI")
		if (err == nil) != ok {
			t.Errorf("response %q: error %v", response, err)
		}
	}
}

// TestInvalidVoiceTuning verifies that out of range voice settings never reach the modem.
func TestInvalidVoiceTuning(t *testing.T) {
	m := &mockModem{response: "OK"}
	fixed := NewATFixedLine(m)

	for _, err := range []error{
		fixed.SetCountryCode("AEE"), fixed.SetCountryCode("ZZ"), fixed.SetCountryCode(""),
		fixed.SetSilenceDetection(256, false), fixed.SetRxGain(-1), fixed.SetTxGain(256), fixed.SetDTMFDuration(-2),
	} {
		if err == nil {
			t.Error("expected an error")
		}
	}
	if m.command != "" {
		t.Errorf("invalid setting reached the modem: %q", m.command)
	}
}

// TestInvalidInput verifies that invalid arguments never reach the modem.
func TestInvalidInput(t *testing.T) {
	m := &mockModem{response: "OK"}
	gsm := NewATGsm(m)

	for _, err := range []error{gsm.Dial(""), gsm.Dial("1\rATZ"), gsm.EnterPIN("12a"), gsm.SetAutoAnswer(-1)} {
		if err == nil {
			t.Error("expected an error")
		}
	}
	if m.command != "" {
		t.Errorf("invalid input reached the modem: %q", m.command)
	}
}
