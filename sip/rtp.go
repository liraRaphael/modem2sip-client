/*
File: rtp.go
Description: Marshals and parses RTP packets.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"encoding/binary"
	"errors"
)

const rtpHeaderSize = 12

var errBadRTP = errors.New("sip: malformed RTP packet")

// rtpPacket holds the RTP header fields used by this package and the payload.
type rtpPacket struct {
	marker      bool
	payloadType uint8
	sequence    uint16
	timestamp   uint32
	ssrc        uint32
	payload     []byte
}

// marshal encodes the packet in wire format, without CSRCs, extension or padding.
func (p rtpPacket) marshal() []byte {
	b := make([]byte, rtpHeaderSize+len(p.payload))
	b[0] = 2 << 6 // version
	b[1] = p.payloadType & 0x7F
	if p.marker {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:], p.sequence)
	binary.BigEndian.PutUint32(b[4:], p.timestamp)
	binary.BigEndian.PutUint32(b[8:], p.ssrc)
	copy(b[rtpHeaderSize:], p.payload)
	return b
}

// parseRTP reads a packet. The payload points into b.
func parseRTP(b []byte) (rtpPacket, error) {
	if len(b) < rtpHeaderSize || b[0]>>6 != 2 {
		return rtpPacket{}, errBadRTP
	}
	start := rtpHeaderSize + 4*int(b[0]&0x0F) // skip CSRCs
	if b[0]&0x10 != 0 {                       // header extension
		if len(b) < start+4 {
			return rtpPacket{}, errBadRTP
		}
		start += 4 + 4*int(binary.BigEndian.Uint16(b[start+2:]))
	}
	end := len(b)
	if b[0]&0x20 != 0 { // padding
		end -= int(b[len(b)-1])
	}
	if start > end {
		return rtpPacket{}, errBadRTP
	}
	return rtpPacket{
		marker:      b[1]&0x80 != 0,
		payloadType: b[1] & 0x7F,
		sequence:    binary.BigEndian.Uint16(b[2:]),
		timestamp:   binary.BigEndian.Uint32(b[4:]),
		ssrc:        binary.BigEndian.Uint32(b[8:]),
		payload:     b[start:end],
	}, nil
}
