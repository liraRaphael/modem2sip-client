package at

import (
	"testing"

	"github.com/liraRaphael/modem2sip-client/modem"
)

type mockModem struct {
	response string
	command  string
}

func (m *mockModem) Close() error               { return nil }
func (m *mockModem) Events() <-chan modem.Event { return nil }
func (m *mockModem) SendAT(cmd []byte) (string, error) {
	m.command = string(cmd)
	return m.response, nil
}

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
	}

	for _, test := range tests {
		if err := test.run(); err != nil || m.command != test.want {
			t.Errorf("sent %q (error %v), expected %q", m.command, err, test.want)
		}
	}
}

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
