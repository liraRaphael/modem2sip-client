/*
File: tone_test.go
Description: Tests of the tone synthesizer: timing in beats, pitch of A4 and silence of the pauses.
Authors: liraRaphael and Claude (AI)
*/

package tone

import (
	"math"
	"testing"
)

// synth is the default of the gateway: A4 at 425 Hz, 60 BPM, 8 kHz.
var synth = Synth{Rate: 8000, Reference: 425, Tempo: 60, Level: 8000}

// render returns n samples of the generator.
func render(g *Generator, n int) []int16 {
	out := make([]int16, n)
	g.Fill(out)
	return out
}

func TestFrequency(t *testing.T) {
	if got := synth.Frequency(A4); math.Abs(got-425) > 1e-9 {
		t.Fatalf("A4 = %v Hz, want 425", got)
	}
	if got := synth.Frequency(A4 + 12); math.Abs(got-850) > 1e-6 {
		t.Fatalf("A5 = %v Hz, want 850", got)
	}
}

func TestDialToneTiming(t *testing.T) {
	// 2 beats of sound and 2 of silence: at 60 BPM, 2 seconds each.
	g := synth.Generator(Cadence{Note: A4, On: 2, Off: 2})
	samples := render(g, 2*8000+2*8000)
	var sound int
	for _, s := range samples[:16000] {
		if s != 0 {
			sound++
		}
	}
	if sound < 15000 {
		t.Fatalf("only %d of the 16000 sound samples are non-zero", sound)
	}
	for i := 16000; i < len(samples); i++ {
		if samples[i] != 0 {
			t.Fatalf("sample %d in the pause is %d, want 0", i, samples[i])
		}
	}
}

func TestDialToneIsContinuous(t *testing.T) {
	// The default dial tone has no pause: every sample after the start has sound.
	samples := render(synth.Generator(Cadence{Note: A4, On: 2, Off: 0}), 3*8000)
	// A sine only touches zero at its crossings, so zeros are rare.
	var zeros int
	for _, s := range samples {
		if s == 0 {
			zeros++
		}
	}
	if zeros > len(samples)/100 {
		t.Fatalf("%d of %d samples are zero: the dial tone is not continuous", zeros, len(samples))
	}
}

func TestBusyToneTiming(t *testing.T) {
	// A quarter of a beat of sound and a quarter of silence: 250 ms each at 60 BPM.
	g := synth.Generator(Cadence{Note: A4, On: 0.25, Off: 0.25})
	samples := render(g, 4000)
	for i := 2000; i < 4000; i++ {
		if samples[i] != 0 {
			t.Fatalf("sample %d in the second half cycle is %d, want 0", i, samples[i])
		}
	}
	var sound int
	for _, s := range samples[:2000] {
		if s != 0 {
			sound++
		}
	}
	if sound < 1500 {
		t.Fatalf("only %d of the 2000 sound samples are non-zero", sound)
	}
}

func TestPitchIs425(t *testing.T) {
	// A sine at 425 Hz crosses zero 850 times per second.
	samples := render(synth.Generator(Cadence{Note: A4, On: 1, Off: 0}), 8000)
	crossings := 0
	for i := 1; i < len(samples); i++ {
		if (samples[i-1] < 0) != (samples[i] < 0) {
			crossings++
		}
	}
	if crossings < 840 || crossings > 860 {
		t.Fatalf("zero crossings in one second = %d, want about 850", crossings)
	}
}

func TestLevelIsBounded(t *testing.T) {
	for _, s := range render(synth.Generator(Cadence{Note: A4, On: 1, Off: 0}), 8000) {
		if s > 8000 || s < -8000 {
			t.Fatalf("sample %d exceeds the level 8000", s)
		}
	}
}

func TestPhaseIsContinuousAcrossFills(t *testing.T) {
	whole := render(synth.Generator(Cadence{Note: A4, On: 1, Off: 0}), 320)
	g := synth.Generator(Cadence{Note: A4, On: 1, Off: 0})
	parts := append(render(g, 160), render(g, 160)...)
	for i := range whole {
		if whole[i] != parts[i] {
			t.Fatalf("sample %d differs when the output is split: %d != %d", i, whole[i], parts[i])
		}
	}
}

func TestSilentCadence(t *testing.T) {
	for _, c := range []Cadence{{Note: A4, On: 0, Off: 1}, {Note: A4, On: 1, Off: -1}} {
		for _, s := range render(synth.Generator(c), 800) {
			if s != 0 {
				t.Fatalf("cadence %+v produced sound", c)
			}
		}
	}
}
