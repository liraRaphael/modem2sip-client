/*
File: g711.go
Description: Implements G.711 A-law and mu-law encoding and decoding of RTP audio payloads.
Authors: liraRaphael and Claude (AI)
*/

package sip

import "math/bits"

// RTP static payload types of the G.711 codecs (RFC 3551).
const (
	payloadPCMU = 0
	payloadPCMA = 8
)

const muLawBias = 0x84

// encodeMuLaw compresses a 16-bit linear sample into a mu-law byte.
func encodeMuLaw(sample int16) byte {
	v, sign := int(sample), 0
	if v < 0 {
		v, sign = -v, 0x80
	}
	v = min(v, 32635) + muLawBias
	exponent := bits.Len(uint(v)) - 8
	mantissa := v >> (exponent + 3) & 0x0F
	return ^byte(sign | exponent<<4 | mantissa)
}

// decodeMuLaw expands a mu-law byte into a 16-bit linear sample.
func decodeMuLaw(b byte) int16 {
	b = ^b
	v := (int(b&0x0F)<<3+muLawBias)<<(b>>4&0x07) - muLawBias
	if b&0x80 != 0 {
		v = -v
	}
	return int16(v)
}

// encodeALaw compresses a 16-bit linear sample into an A-law byte.
func encodeALaw(sample int16) byte {
	v, mask := int(sample), 0xD5
	if v < 0 {
		v, mask = -v-1, 0x55
	}
	exponent := max(bits.Len(uint(v))-8, 0)
	shift := max(exponent+3, 4)
	return byte((exponent<<4 | v>>shift&0x0F) ^ mask)
}

// decodeALaw expands an A-law byte into a 16-bit linear sample.
func decodeALaw(b byte) int16 {
	b ^= 0x55
	exponent := int(b >> 4 & 0x07)
	v := int(b&0x0F)<<4 + 8
	if exponent > 0 {
		v = (v + 0x100) << (exponent - 1)
	}
	if b&0x80 == 0 {
		v = -v
	}
	return int16(v)
}

// encodeG711 writes one byte per sample of pcm into a new payload.
func encodeG711(payloadType uint8, pcm []int16) []byte {
	encode := encodeMuLaw
	if payloadType == payloadPCMA {
		encode = encodeALaw
	}
	out := make([]byte, len(pcm))
	for i, s := range pcm {
		out[i] = encode(s)
	}
	return out
}

// decodeG711 converts a payload into PCM samples. Any payload type other than
// PCMA is decoded as mu-law.
func decodeG711(payloadType uint8, payload []byte) []int16 {
	decode := decodeMuLaw
	if payloadType == payloadPCMA {
		decode = decodeALaw
	}
	out := make([]int16, len(payload))
	for i, b := range payload {
		out[i] = decode(b)
	}
	return out
}
