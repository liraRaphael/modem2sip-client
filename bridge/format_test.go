package bridge

import (
	"testing"

	"github.com/liraRaphael/modem2sip-client/filter"
)

// TestSilenceOfEachFormat verifies where silence sits in each 8-bit format:
// 128 for unsigned PCM, 0 for signed PCM.
func TestSilenceOfEachFormat(t *testing.T) {
	if got := toPCM16(128, filter.PCMU8); got != 0 {
		t.Errorf("unsigned 128 = %d, want 0", got)
	}
	if got := toPCM16(0, filter.PCMS8); got != 0 {
		t.Errorf("signed 0 = %d, want 0", got)
	}
	if got := toPCM16(0xFF, filter.PCMS8); got != -256 {
		t.Errorf("signed -1 = %d, want -256", got)
	}
}

// TestEightBitRoundTrip verifies that every 8-bit sample survives the conversion
// to PCM16 and back, in both formats.
func TestEightBitRoundTrip(t *testing.T) {
	for _, f := range []filter.Format{filter.PCMU8, filter.PCMS8} {
		for b := range 256 {
			if got := fromPCM16(toPCM16(byte(b), f), f); got != byte(b) {
				t.Errorf("format %d: %d -> %d", f, b, got)
			}
		}
	}
}

// TestEightBitSaturates verifies that samples beyond the range of a signed 8-bit
// format are clamped, not wrapped around.
func TestEightBitSaturates(t *testing.T) {
	if got := fromPCM16(32767, filter.PCMS8); got != 0x7F {
		t.Errorf("max = %#x, want 0x7F", got)
	}
	if got := fromPCM16(-32768, filter.PCMS8); got != 0x80 {
		t.Errorf("min = %#x, want 0x80", got)
	}
}
