package bridge

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"go.uber.org/zap"
)

// TestLevelMeterPassesAudioUnchanged verifies that a levelMeter returns the
// audio it reads as it was, and measures its peak and sample count.
func TestLevelMeterPassesAudioUnchanged(t *testing.T) {
	samples := []int16{1000, -2000, 0, 500}
	in := make([]byte, 0, 2*len(samples))
	for _, s := range samples {
		in = binary.LittleEndian.AppendUint16(in, uint16(s))
	}

	m := newLevelMeter(bytes.NewReader(in), "test", zap.NewNop())
	out, err := io.ReadAll(m)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("audio changed: got %v, want %v", out, in)
	}
	if m.peak != 2000 {
		t.Errorf("peak = %d, want 2000", m.peak)
	}
	if m.count != len(samples) {
		t.Errorf("samples = %d, want %d", m.count, len(samples))
	}
}
