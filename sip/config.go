/*
File: config.go
Description: Defines the SIP account configuration for the Asterisk server, its defaults and validation.
Also detects the local IP address used to reach the server.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	TransportUDP = "udp"
	TransportTCP = "tcp"
	TransportTLS = "tls"

	CodecPCMA = "pcma" // G.711 A-law
	CodecPCMU = "pcmu" // G.711 mu-law

	defaultPort    = 5060
	defaultTLSPort = 5061
)

// Config is the account used on the Asterisk server.
type Config struct {
	// Server is the Asterisk address, "host" or "host:port" (default 5060).
	Server    string
	Transport string // TransportUDP (default), TransportTCP or TransportTLS

	Username string
	Password string

	// LocalIP is announced in SIP and SDP and used to listen. It is detected
	// from the route to Server when empty.
	LocalIP   string
	LocalPort int // SIP port; 0 picks a free one

	// RTPPortMin and RTPPortMax limit the audio ports. Zero in both picks any.
	RTPPortMin, RTPPortMax int

	// RegisterExpiry is how long each registration lasts (default 5 min).
	RegisterExpiry time.Duration
	// DisableRegistration is for Asterisk endpoints with a static contact.
	DisableRegistration bool

	// TLS is used with TransportTLS. Without a certificate, a temporary self
	// signed one serves the listener. Nil verifies against the system roots.
	TLS *tls.Config
	// SRTP encrypts the audio (SDES, AES_CM_128_HMAC_SHA1_80) and refuses calls
	// without it. The keys travel in the SDP, so use it with TLS.
	SRTP bool
	// SymmetricRTP accepts audio from any address and answers to it, for an
	// Asterisk behind NAT. Anyone who finds the port can then inject audio.
	SymmetricRTP bool
	// AllowTransfer accepts REFER and reports it on Call.Transfers.
	AllowTransfer bool

	// The fields below take their default when zero or negative.

	// RegisterRetry is the wait after a failed renewal (default 15s).
	RegisterRetry time.Duration
	// RequestTimeout limits each SIP request (default 10s).
	RequestTimeout time.Duration
	// RingTimeout is how long an inbound call may ring (default 90s).
	RingTimeout time.Duration
	// IncomingBuffer is how many calls may wait in Incoming (default 4).
	IncomingBuffer int
	// UserAgent identifies this program (default Username).
	UserAgent string

	// Codecs lists CodecPCMA and CodecPCMU in order of preference. Only these
	// are offered and accepted (default both, A-law first).
	Codecs []string
	// JitterBuffer is how much received audio may wait to be read, in steps of
	// 20ms (default 100ms).
	JitterBuffer time.Duration
	// SendAhead is how far ahead of real time Write goes before it blocks
	// (default 60ms).
	SendAhead time.Duration

	// DTMFDuration is the length of a sent tone, in steps of 20ms, up to 8s
	// (default 120ms).
	DTMFDuration time.Duration
	// DTMFVolume is the power of a sent tone in -dBm0, 1 to 63 (default 10).
	DTMFVolume int
	// DTMFPayload is the RTP payload type offered for DTMF, 96 to 127
	// (default 101).
	DTMFPayload int
	// DTMFBuffer is how many received keys may wait to be read (default 32).
	DTMFBuffer int
}

// withDefaults fills the optional fields.
func (c Config) withDefaults() Config {
	duration := func(value *time.Duration, fallback time.Duration) {
		if *value <= 0 {
			*value = fallback
		}
	}
	number := func(value *int, fallback int) {
		if *value <= 0 {
			*value = fallback
		}
	}
	duration(&c.RegisterExpiry, 5*time.Minute)
	duration(&c.RegisterRetry, 15*time.Second)
	duration(&c.RequestTimeout, 10*time.Second)
	duration(&c.RingTimeout, 90*time.Second)
	duration(&c.JitterBuffer, 100*time.Millisecond)
	duration(&c.SendAhead, 60*time.Millisecond)
	duration(&c.DTMFDuration, 120*time.Millisecond)
	number(&c.IncomingBuffer, 4)
	number(&c.DTMFVolume, 10)
	number(&c.DTMFPayload, 101)
	number(&c.DTMFBuffer, 32)
	if c.UserAgent == "" {
		c.UserAgent = c.Username
	}
	if len(c.Codecs) == 0 {
		c.Codecs = []string{CodecPCMA, CodecPCMU}
	}
	return c
}

// payloads returns the RTP payload types of Codecs.
func (c Config) payloads() ([]uint8, error) {
	var out []uint8
	for _, name := range c.Codecs {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case CodecPCMA:
			out = append(out, payloadPCMA)
		case CodecPCMU:
			out = append(out, payloadPCMU)
		default:
			return nil, fmt.Errorf("sip: unsupported codec %q", name)
		}
	}
	return out, nil
}

// normalize validates the configuration and fills the defaults.
func (c Config) normalize() (Config, error) {
	if c.Server == "" {
		return c, errors.New("sip: server is required")
	}
	if _, _, err := net.SplitHostPort(c.Server); err != nil {
		port := defaultPort
		if strings.EqualFold(c.Transport, TransportTLS) {
			port = defaultTLSPort
		}
		c.Server = net.JoinHostPort(c.Server, strconv.Itoa(port))
	}
	if _, _, err := c.serverHostPort(); err != nil {
		return c, err
	}
	if c.Username == "" || !isDialable(c.Username) {
		return c, fmt.Errorf("sip: invalid username %q", c.Username)
	}

	c.Transport = strings.ToLower(c.Transport)
	switch c.Transport {
	case "":
		c.Transport = TransportUDP
	case TransportUDP, TransportTCP, TransportTLS:
	default:
		return c, fmt.Errorf("sip: unsupported transport %q", c.Transport)
	}

	if c.RTPPortMin < 0 || c.RTPPortMax > 65535 || c.RTPPortMax < c.RTPPortMin {
		return c, fmt.Errorf("sip: invalid RTP port range %d-%d", c.RTPPortMin, c.RTPPortMax)
	}
	c = c.withDefaults()
	if _, err := c.payloads(); err != nil {
		return c, err
	}
	if c.DTMFVolume > 63 {
		return c, fmt.Errorf("sip: invalid DTMF volume %d", c.DTMFVolume)
	}
	if c.DTMFPayload < 96 || c.DTMFPayload > 127 {
		return c, fmt.Errorf("sip: invalid DTMF payload type %d", c.DTMFPayload)
	}
	if c.DTMFDuration > 8*time.Second {
		return c, fmt.Errorf("sip: DTMF duration %s is too long", c.DTMFDuration)
	}
	return c, nil
}

// serverHostPort splits Server into host and port, rejecting an empty host or invalid port.
func (c Config) serverHostPort() (string, int, error) {
	host, portText, err := net.SplitHostPort(c.Server)
	if err != nil {
		return "", 0, fmt.Errorf("sip: invalid server %q: %w", c.Server, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || host == "" || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("sip: invalid server %q", c.Server)
	}
	return host, port, nil
}

// localIPFor returns the address of the interface that routes to server.
func localIPFor(server string) (string, error) {
	// Dialing UDP sends nothing, it only selects the route.
	conn, err := net.Dial("udp", server)
	if err != nil {
		return "", fmt.Errorf("sip: detect local IP: %w", err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String(), nil
}
