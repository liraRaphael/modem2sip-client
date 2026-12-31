/*
File: vad.go
Description: Voice activity detection, telling speech apart from steady background noise by tracking the noise floor.
Authors: liraRaphael and Claude (AI)
*/

package filter

import "math"

// voiceDetector tells speech from steady noise, however loud: speech has
// pauses, so the quietest recent level is the noise.
type voiceDetector struct {
	gate           float64 // RMS below this is never speech
	power, floor   float64
	count          int
	current, saved float64 // minimum of this window and of the previous one
}

const vadWindow = SampleRate * 3 / 2 // 1.5 s

// newVoiceDetector creates a detector that ignores anything whose RMS is below gate.
func newVoiceDetector(gate float64) voiceDetector {
	return voiceDetector{gate: gate, current: math.Inf(1), saved: math.Inf(1)}
}

// speech takes the next sample, updates the noise floor and reports whether speech is present.
func (v *voiceDetector) speech(x float64) bool {
	v.power += 0.005 * (x*x - v.power) // 25 ms average
	// The average starts at zero: wait for it before taking minimums.
	// Nothing is speech until the noise is known.
	if v.count++; v.count <= SampleRate/8 {
		return false
	}
	v.current = min(v.current, v.power)
	if v.count >= vadWindow {
		v.saved, v.current, v.count = v.current, math.Inf(1), SampleRate/8
	}
	v.floor = min(v.saved, v.current)
	if math.IsInf(v.floor, 1) {
		v.floor = 0
	}
	// Above the gate and 6 dB above the noise.
	return v.power > v.gate*v.gate && v.power > 4*v.floor
}
