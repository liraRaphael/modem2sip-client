package modem

import "testing"

// TestAudioLevel verifies the minimum, maximum and mean of the samples recorded
// for the voice statistics, and that an empty level reports a zero mean.
func TestAudioLevel(t *testing.T) {
	var empty audioLevel
	if got := empty.mean(); got != 0 {
		t.Fatalf("empty mean = %v, want 0", got)
	}

	var l audioLevel
	l.add([]byte{128, 128, 120})
	l.add([]byte{140})
	if l.min != 120 || l.max != 140 {
		t.Errorf("min, max = %d, %d; want 120, 140", l.min, l.max)
	}
	if want := float64(128+128+120+140) / 4; l.mean() != want {
		t.Errorf("mean = %v, want %v", l.mean(), want)
	}
}
