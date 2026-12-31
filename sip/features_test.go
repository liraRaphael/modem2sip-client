/*
File: features_test.go
Description: Tests for SRTP and TLS calls, DTMF INFO and REFER parsing, and SDP crypto attributes.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"context"
	"crypto/tls"
	"testing"
	"time"

	sipmsg "github.com/emiago/sipgo/sip"
	"go.uber.org/zap"
)

// startWith starts a client registered on the fake Asterisk and closes it when the test ends.
func startWith(t *testing.T, f *fakeAsterisk, config Config) Client {
	t.Helper()
	config.Server, config.Username, config.Password, config.LocalIP = f.address, "modem", "secret", testIP
	client, err := NewClient(config, zap.NewNop())
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, client.Start(ctx))
	t.Cleanup(func() { client.Close() })
	return client
}

// TestSRTPAndTLS verifies audio and hangup over SRTP, with and without TLS signaling.
func TestSRTPAndTLS(t *testing.T) {
	for name, mode := range map[string]Config{
		"srtp": {SRTP: true},
		"tls":  {SRTP: true, Transport: TransportTLS, TLS: &tls.Config{InsecureSkipVerify: true}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeAsterisk(t, mode)
			client := startWith(t, f, mode)

			call, err := client.Dial(context.Background(), "100", DialOptions{})
			must(t, err)
			checkAudio(t, call, f.media)
			checkAudio(t, f.media, call)
			must(t, call.Hangup(context.Background()))
			receive(t, f.byes)
		})
	}
}

// TestInfoAndReferParsing verifies DTMF digits from INFO bodies and the user from REFER targets.
func TestInfoAndReferParsing(t *testing.T) {
	for body, want := range map[string]byte{"Signal=5\r\nDuration=100\r\n": '5', "Signal= #\r\n": '#', "Signal=10": 0} {
		req := sipmsg.NewRequest(sipmsg.INFO, sipmsg.Uri{Host: testIP})
		req.AppendHeader(sipmsg.NewHeader("Content-Type", "application/dtmf-relay"))
		contentType := sipmsg.ContentTypeHeader("application/dtmf-relay")
		req.RemoveHeader("Content-Type")
		req.AppendHeader(&contentType)
		req.SetBody([]byte(body))
		if got, _ := infoDigit(req); got != want {
			t.Errorf("infoDigit(%q) = %q", body, got)
		}
	}
	if got := referUser("<sip:200@10.0.0.1>"); got != "200" {
		t.Errorf("referUser = %q", got)
	}
}

// TestSDPCrypto verifies that SRTP keys survive SDP and that SRTP without a key is rejected.
func TestSDPCrypto(t *testing.T) {
	key := make([]byte, keyLength+saltLength)
	key[0] = 7
	s, err := parseSDP(buildSDP(testIP, 4000, 1, []uint8{payloadPCMA}, 101, sdpCrypto{tag: "2", key: key}))
	if err != nil || s.tag != "2" || string(s.key) != string(key) {
		t.Errorf("parseSDP = %+v, %v", s, err)
	}
	if _, err := parseSDP([]byte("c=IN IP4 1.2.3.4\nm=audio 4000 RTP/SAVP 8\n")); err == nil {
		t.Error("accepted SRTP without a key")
	}
}
