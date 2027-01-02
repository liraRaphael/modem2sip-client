/*
File: at_test.go
Description: Unit tests of the AT command sets, run against a mock modem.
Authors: liraRaphael and Claude (AI)
*/

package at

import (
	"context"
	"slices"
	"strings"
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
		{func() error { return fixed.SetVoiceCodec(1, 8000) }, "AT+VSM=1,8000,0,0"},
		{func() error { return gsm.Dial("+5511999") }, "ATD+5511999;"},
		{gsm.Hangup, "AT+CHUP"},
		{func() error { return gsm.EnterPIN("1234") }, `AT+CPIN="1234"`},
		{func() error { return gsm.SetCallerID(true) }, "AT+CLIP=1"},
		{func() error { return fixed.SetCountryCode("ae") }, "AT+GCI=AE"},
		{func() error { return fixed.SetSilenceDetection(128, 0) }, "AT+VSD=128,0"},
		{func() error { return fixed.SetSilenceDetection(128, 50) }, "AT+VSD=128,50"},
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
		fixed.SetSilenceDetection(256, 0), fixed.SetRxGain(-1), fixed.SetTxGain(256), fixed.SetDTMFDuration(-2),
	} {
		if err == nil {
			t.Error("expected an error")
		}
	}
	if m.command != "" {
		t.Errorf("invalid setting reached the modem: %q", m.command)
	}
}

// answerModem answers each command from a table and rejects the others with ERROR.
type answerModem struct {
	modem.Modem
	answers map[string]string
	sent    []string
}

// SendATContext records cmd and returns its configured answer.
func (m *answerModem) SendATContext(_ context.Context, cmd []byte) (string, error) {
	m.sent = append(m.sent, string(cmd))
	if response, ok := m.answers[string(cmd)]; ok {
		return response, nil
	}
	return "ERROR", nil
}

// TestRejectedSettingListsSupportedValues verifies that a rejected setting asks the
// modem for its supported values with "?" and adds them to the error.
func TestRejectedSettingListsSupportedValues(t *testing.T) {
	m := &answerModem{answers: map[string]string{
		"AT+FCLASS=8": "OK",
		"AT+VGR=?":    "+VGR: (0-127)\r\nOK",
	}}
	err := NewATFixedLine(m).SetRxGain(200)
	if err == nil || !strings.Contains(err.Error(), "+VGR: (0-127)") {
		t.Fatalf("error %v, want the supported values", err)
	}
	if want := []string{"AT+FCLASS=8", "AT+VGR=200", "AT+VGR=?"}; !slices.Equal(m.sent, want) {
		t.Errorf("sent %q, want %q", m.sent, want)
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

// TestDialCommandBeforeVoice verifies that the number is dialed in data class with
// ";", and that voice class and the line come only afterwards, as pstnxsip does.
func TestDialCommandBeforeVoice(t *testing.T) {
	m := &answerModem{answers: map[string]string{
		"AT+FCLASS=0": "OK", "ATD123;": "OK", "AT+FCLASS=8": "OK", "AT+VLS=1": "OK",
	}}
	line := NewATFixedLine(m)
	if err := line.DialCommand(context.Background(), "123"); err != nil {
		t.Fatalf("DialCommand() error = %v", err)
	}
	if err := line.SelectLine(LineOn); err != nil {
		t.Fatalf("SelectLine() error = %v", err)
	}
	want := []string{"AT+FCLASS=0", "ATD123;", "AT+FCLASS=8", "AT+VLS=1"}
	if !slices.Equal(m.sent, want) {
		t.Errorf("sent %q, want %q", m.sent, want)
	}
}

// TestVoiceClassFollowsModeChanges verifies that voice class is set again before a
// voice command or a dial once any command changed the modem class.
func TestVoiceClassFollowsModeChanges(t *testing.T) {
	for _, change := range []string{"ATZ", "AT&F", "AT+FCLASS=0", "at+fclass = 1"} {
		m := &answerModem{answers: map[string]string{
			change: "OK", "AT+FCLASS=8": "OK", "AT+VLS=1": "OK", "ATD123": "OK",
		}}
		line := NewATFixedLine(m)
		for _, step := range []func() error{
			func() error { return line.SelectLine(LineOn) },
			func() error { _, err := line.Send(change); return err },
			func() error { return line.Dial("123") },
		} {
			if err := step(); err != nil {
				t.Fatalf("%s: %v", change, err)
			}
		}
		want := []string{"AT+FCLASS=8", "AT+VLS=1", change, "AT+FCLASS=8", "ATD123"}
		if !slices.Equal(m.sent, want) {
			t.Errorf("sent %q, want %q", m.sent, want)
		}
	}
}
