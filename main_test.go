/*
File: main_test.go
Description: Tests for the modem setup sequence, using a fake modem.
Authors: liraRaphael and Claude (AI)
*/

package main

import (
	"context"
	"slices"
	"testing"

	"go.uber.org/zap"

	"github.com/liraRaphael/modem2sip-client/config"
	"github.com/liraRaphael/modem2sip-client/modem"
)

// fakeModem is a modem.Modem that records the commands it receives.
type fakeModem struct {
	modem.Modem // the methods not used here
	pinStatus   string
	commands    []string
}

// Close does nothing.
func (m *fakeModem) Close() error { return nil }

// Events returns a nil channel, as no event is ever emitted.
func (m *fakeModem) Events() <-chan modem.Event { return nil }

// SendATContext behaves as SendAT, ignoring the context.
func (m *fakeModem) SendATContext(_ context.Context, cmd []byte) (string, error) {
	return m.SendAT(cmd)
}

// SendAT records the command and answers OK, preceded by pinStatus for AT+CPIN?.
func (m *fakeModem) SendAT(cmd []byte) (string, error) {
	m.commands = append(m.commands, string(cmd))
	if string(cmd) == "AT+CPIN?" {
		return m.pinStatus + "\nOK", nil
	}
	return "OK", nil
}

// TestSetupModem verifies the commands sent for each line type and SIM state.
func TestSetupModem(t *testing.T) {
	tests := []struct {
		name      string
		cfg       config.Data
		pinStatus string
		want      []string
	}{
		{
			name: "fxo",
			cfg: config.Data{ModemLineType: "fxo", ModemReset: true, ModemCallerID: true,
				ModemVoiceCodec: 1, ModemVoiceSampleRate: 8000, ModemInitCommands: "ATM0 | AT+VLS=0",
				ModemSilenceMode: -1, ModemVoiceRxGain: -1, ModemVoiceTxGain: -1, ModemVoiceDTMFDuration: -1},
			want: []string{"ATZ", "ATE0", "AT+FCLASS=8", "AT+VCID=1", "AT+VSM=1,8000,0,0", "ATS0=0", "ATM0", "AT+VLS=0"},
		},
		{
			name: "fxo voice tuning",
			cfg: config.Data{ModemLineType: "fxo", ModemCallerID: false, ModemVoiceCodec: -1,
				ModemCountryCode: "ae", ModemSilenceEnabled: true, ModemSilenceMode: 128, ModemSilenceDetection: false,
				ModemVoiceRxGain: 100, ModemVoiceTxGain: -1, ModemVoiceDTMFDuration: 30},
			want: []string{"ATE0", "AT+GCI=AE", "AT+FCLASS=8", "AT+VCID=0", "AT+VSD=128,0", "AT+VTD=30", "AT+VGR=100", "ATS0=0"},
		},
		{
			name:      "locked gsm",
			cfg:       config.Data{ModemLineType: "GSM", ModemPIN: "1234", ModemVoiceCodec: -1},
			pinStatus: "+CPIN: SIM PIN",
			want:      []string{"ATE0", "AT+CPIN?", `AT+CPIN="1234"`, "AT+CLIP=0", "ATS0=0"},
		},
		{
			name:      "unlocked gsm",
			cfg:       config.Data{ModemLineType: "gsm", ModemPIN: "1234"},
			pinStatus: "+CPIN: READY",
			want:      []string{"ATE0", "AT+CPIN?", "AT+CLIP=0", "ATS0=0"},
		},
	}

	for _, test := range tests {
		m := &fakeModem{pinStatus: test.pinStatus}
		if err := setupModem(&test.cfg, m); err != nil || !slices.Equal(m.commands, test.want) {
			t.Errorf("%s: sent %q (error %v), expected %q", test.name, m.commands, err, test.want)
		}
	}

	if err := setupModem(&config.Data{ModemLineType: "isdn"}, &fakeModem{}); err == nil {
		t.Error("accepted an unknown line type")
	}
}

// TestSIPClientDisabled verifies that no client is built, nor the SIP settings
// checked, when SIP is disabled.
func TestSIPClientDisabled(t *testing.T) {
	client, err := newSIPClient(&config.Data{}, zap.NewNop())
	if client != nil || err != nil {
		t.Errorf("newSIPClient() = %v, %v, want no client", client, err)
	}
}
