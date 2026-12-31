/*
File: codec_test.go
Description: Tests for the G.711 codecs, RTP packets, SDP handling, text safety and configuration validation.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"bytes"
	"slices"
	"testing"
)

// Every code word must survive a decode and encode round trip.
func TestG711RoundTrip(t *testing.T) {
	for i := range 256 {
		b := byte(i)
		if got := encodeALaw(decodeALaw(b)); got != b {
			t.Errorf("A-law %#x: got %#x", b, got)
		}
		// mu-law has two codes for zero.
		if got := encodeMuLaw(decodeMuLaw(b)); got != b && b != 0x7F {
			t.Errorf("mu-law %#x: got %#x", b, got)
		}
	}
}

// TestG711Error verifies that the codec quantization error stays within bounds for every sample.
func TestG711Error(t *testing.T) {
	for v := -32768; v <= 32767; v++ {
		sample := int16(v)
		limit := max(v, -v)/16 + 16
		for name, got := range map[string]int16{
			"A-law":  decodeALaw(encodeALaw(sample)),
			"mu-law": decodeMuLaw(encodeMuLaw(sample)),
		} {
			if diff := int(got) - v; diff > limit+600*max(v, -v)/32768 || -diff > limit+600*max(v, -v)/32768 {
				t.Fatalf("%s(%d) = %d", name, v, got)
			}
		}
	}
}

// TestRTPRoundTrip verifies RTP marshal and parse, and that malformed packets are rejected.
func TestRTPRoundTrip(t *testing.T) {
	want := rtpPacket{marker: true, payloadType: 8, sequence: 65535, timestamp: 1 << 31, ssrc: 7, payload: []byte{1, 2, 3}}
	got, err := parseRTP(want.marshal())
	if err != nil || !bytes.Equal(got.payload, want.payload) || got.sequence != want.sequence ||
		got.timestamp != want.timestamp || !got.marker || got.payloadType != 8 || got.ssrc != 7 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, bad := range [][]byte{nil, make([]byte, 12), {0x90, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, {0xA0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 200}} {
		if _, err := parseRTP(bad); err == nil {
			t.Errorf("parseRTP(%v) accepted", bad)
		}
	}
}

// TestSDP verifies SDP building and parsing, including codec restriction and rejection.
func TestSDP(t *testing.T) {
	got, err := parseSDP(buildSDP("10.0.0.2", 4000, 1, []uint8{payloadPCMA, payloadPCMU}, payloadDTMF))
	if err != nil || got.address.String() != "10.0.0.2:4000" || got.codec != payloadPCMA || got.dtmf != payloadDTMF {
		t.Fatalf("got %+v, %v", got, err)
	}

	body := []byte("v=0\nc=IN IP4 10.0.0.1\nm=audio 5004 RTP/AVP 111 0 96\nc=IN IP4 10.0.0.9\n" +
		"a=rtpmap:96 telephone-event/8000\nm=video 6000 RTP/AVP 99\nc=IN IP4 10.0.0.7\n")
	got, err = parseSDP(body)
	if err != nil || got.address.String() != "10.0.0.9:5004" || got.codec != payloadPCMU || got.dtmf != 96 {
		t.Fatalf("got %+v, %v", got, err)
	}

	got, err = parseSDP(buildSDP("10.0.0.2", 4000, 1, []uint8{payloadPCMA, payloadPCMU}, noDTMF), payloadPCMU)
	if err != nil || got.codec != payloadPCMU {
		t.Fatalf("restricted codecs: got %+v, %v", got, err)
	}

	if _, err := parseSDP([]byte("c=IN IP4 10.0.0.1\nm=audio 5004 RTP/AVP 18\n")); err == nil {
		t.Error("accepted SDP without G.711")
	}
}

// TestTextSafety verifies name sanitizing and dialable user validation.
func TestTextSafety(t *testing.T) {
	if got := sanitizeName("Ana\r\nVia: x \"<y>\""); got != "AnaVia: x y" {
		t.Errorf("sanitizeName = %q", got)
	}
	bad := []string{"", "1 2", "1@host", "1;x=y", "1\r\n", "<1>"}
	if i := slices.IndexFunc(bad, isDialable); i >= 0 {
		t.Errorf("isDialable(%q) = true", bad[i])
	}
}

// TestConfig verifies configuration defaults and rejection of invalid values.
func TestConfig(t *testing.T) {
	got, err := Config{Server: "pbx.local", Username: "modem"}.normalize()
	if err != nil || got.Server != "pbx.local:5060" || got.Transport != TransportUDP {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, c := range []Config{
		{},
		{Server: "pbx"},
		{Server: "pbx:0", Username: "a"},
		{Server: "pbx", Username: "a", Transport: "sctp"},
		{Server: "pbx", Username: "a", RTPPortMin: 20000},
		{Server: "pbx", Username: "a", Codecs: []string{"g729"}},
		{Server: "pbx", Username: "a", DTMFPayload: 8},
	} {
		if _, err := c.normalize(); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
