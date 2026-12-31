/*
File: sdp.go
Description: Parses and builds the SDP bodies that negotiate G.711 audio, DTMF events and SRTP keys.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

// Marks that the other side does not take DTMF events.
const noDTMF = 0

// session is the part of an SDP body that matters for G.711 audio.
type session struct {
	address *net.UDPAddr
	codec   uint8
	dtmf    uint8
	// SRTP key and salt of the other side, nil for plain RTP.
	key []byte
	tag string
}

const (
	cryptoSuite = "AES_CM_128_HMAC_SHA1_80"
	keyLength   = 16
	saltLength  = 14
)

// sdpCrypto is our side of SRTP (RFC 4568).
type sdpCrypto struct {
	tag string
	key []byte // key followed by salt
}

var errNoAudio = errors.New("sip: SDP has no usable G.711 audio")

// parseSDP reads an offer or answer and picks its first codec among the allowed
// ones, or among both G.711 codecs when none are given.
func parseSDP(body []byte, allowed ...uint8) (session, error) {
	if len(allowed) == 0 {
		allowed = []uint8{payloadPCMA, payloadPCMU}
	}

	var (
		sessionIP, mediaIP string
		port               int
		formats            []uint8
		dtmf               uint8 = noDTMF
		media              string
		secure             bool
		srtpKey            []byte
		tag                string
	)

	for line := range strings.SplitSeq(string(body), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		fields := strings.Fields(value)

		switch key {
		case "m":
			media = ""
			if len(fields) < 4 {
				continue
			}
			media = fields[0]
			if media != "audio" || port != 0 {
				media = "other"
				continue
			}
			port, _ = strconv.Atoi(fields[1])
			secure = strings.Contains(fields[2], "SAVP")
			for _, f := range fields[3:] {
				if n, err := strconv.ParseUint(f, 10, 7); err == nil {
					formats = append(formats, uint8(n))
				}
			}
		case "c":
			if len(fields) != 3 {
				continue
			}
			switch media {
			case "":
				sessionIP = fields[2]
			case "audio":
				mediaIP = fields[2]
			}
		case "a":
			if strings.HasPrefix(value, "crypto:") && media == "audio" && srtpKey == nil {
				if len(fields) >= 3 && fields[1] == cryptoSuite {
					encoded, _, _ := strings.Cut(strings.TrimPrefix(fields[2], "inline:"), "|")
					if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(decoded) == keyLength+saltLength {
						srtpKey, tag = decoded, strings.TrimPrefix(fields[0], "crypto:")
					}
				}
				continue
			}
			rest, found := strings.CutPrefix(value, "rtpmap:")
			if media != "audio" || !found {
				continue
			}
			number, encoding, _ := strings.Cut(rest, " ")
			if strings.EqualFold(encoding, "telephone-event/8000") {
				if n, err := strconv.ParseUint(number, 10, 7); err == nil {
					dtmf = uint8(n)
				}
			}
		}
	}

	if mediaIP == "" {
		mediaIP = sessionIP
	}
	ip := net.ParseIP(mediaIP)
	codec := slices.IndexFunc(formats, func(f uint8) bool { return slices.Contains(allowed, f) })
	if ip == nil || port <= 0 || port > 65535 || codec < 0 {
		return session{}, errNoAudio
	}
	if secure && srtpKey == nil {
		return session{}, errNoAudio
	}
	if !secure {
		srtpKey = nil
	}
	return session{address: &net.UDPAddr{IP: ip, Port: port}, codec: formats[codec], dtmf: dtmf, key: srtpKey, tag: tag}, nil
}

// buildSDP describes our audio. An offer lists both codecs; an answer only the
// ones chosen from the offer.
func buildSDP(ip string, port int, id uint32, codecs []uint8, dtmf uint8, crypto ...sdpCrypto) []byte {
	family := "IP4"
	if strings.Contains(ip, ":") {
		family = "IP6"
	}

	var formats, attributes strings.Builder
	for _, codec := range codecs {
		name := "PCMU"
		if codec == payloadPCMA {
			name = "PCMA"
		}
		fmt.Fprintf(&formats, " %d", codec)
		fmt.Fprintf(&attributes, "a=rtpmap:%d %s/8000\r\n", codec, name)
	}
	if dtmf != noDTMF {
		fmt.Fprintf(&formats, " %d", dtmf)
		fmt.Fprintf(&attributes, "a=rtpmap:%d telephone-event/8000\r\na=fmtp:%d 0-15\r\n", dtmf, dtmf)
	}

	profile := "RTP/AVP"
	for _, c := range crypto {
		profile = "RTP/SAVP"
		fmt.Fprintf(&attributes, "a=crypto:%s %s inline:%s\r\n", c.tag, cryptoSuite, base64.StdEncoding.EncodeToString(c.key))
	}

	return fmt.Appendf(nil, "v=0\r\no=- %d %d IN %s %s\r\ns=modem2sip\r\nc=IN %s %s\r\nt=0 0\r\n"+
		"m=audio %d %s%s\r\n%sa=ptime:20\r\na=sendrecv\r\n",
		id, id, family, ip, family, ip, port, profile, formats.String(), attributes.String())
}
