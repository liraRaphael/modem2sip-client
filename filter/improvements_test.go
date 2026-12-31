/*
File: improvements_test.go
Description: Tests of automatic echo delay, gain behavior on steady noise, tone preservation and the flush at the end of a stream.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"bytes"
	"io"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// noiseFrame returns n samples of Gaussian noise with a fixed seed.
func noiseFrame(n int, amplitude float64) []int16 {
	r := rand.New(rand.NewPCG(1, 2))
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(r.NormFloat64() * amplitude)
	}
	return out
}

// TestAutoEchoDelay verifies that an echo far beyond the filter tail is found and removed.
func TestAutoEchoDelay(t *testing.T) {
	const delay = 2000 // 250 ms, far outside the 64 ms tail
	sent := noiseFrame(SampleRate*8, 4000)
	line := make([]int16, len(sent))
	for i := delay; i < len(line); i++ {
		line[i] = sent[i-delay] / 3
	}
	before := rms(line[len(line)-SampleRate:])

	e := NewEchoCanceller(EchoConfig{AutoDelay: true, Suppress: true})
	for i := 0; i < len(sent); i += 160 {
		e.Reference(append([]int16(nil), sent[i:i+160]...))
		e.Process(line[i : i+160])
	}
	if after := rms(line[len(line)-SampleRate:]); after > before/10 {
		t.Errorf("echo RMS %.0f, was %.0f", after, before)
	}
}

// TestGainIgnoresSteadyNoise verifies that the gain control does not amplify steady noise.
func TestGainIgnoresSteadyNoise(t *testing.T) {
	noise := noiseFrame(SampleRate*6, 800) // well above the gate
	level := rms(noise)
	NewGainControl(GainConfig{}).Process(noise)
	if got := rms(noise[len(noise)-SampleRate:]); got > level*1.3 {
		t.Errorf("noise RMS %.0f became %.0f", level, got)
	}
}

// TestNoiseKeepsTones verifies that KeepTones preserves a steady signalling tone.
func TestNoiseKeepsTones(t *testing.T) {
	tone := make([]int16, SampleRate*4)
	for i := range tone {
		tone[i] = int16(4000 * math.Sin(2*math.Pi*425*float64(i)/SampleRate))
	}
	level := rms(tone)
	NewNoiseSuppressor(NoiseConfig{KeepTones: true, Window: 500 * time.Millisecond}).Process(tone)
	if got := rms(tone[len(tone)-SampleRate:]); got < level*0.9 {
		t.Errorf("tone RMS %.0f became %.0f", level, got)
	}
}

// TestFlushAtEnd verifies that audio held by the filters is returned at the end of the stream.
func TestFlushAtEnd(t *testing.T) {
	src := make([]byte, 3200)
	out, err := io.ReadAll(NewReader(bytes.NewReader(src), PCM16, Chain{NewNoiseSuppressor(NoiseConfig{})}))
	if err != nil || len(out) != len(src)+2*windowSize {
		t.Errorf("read %d bytes (%v), expected %d", len(out), err, len(src)+2*windowSize)
	}
}
