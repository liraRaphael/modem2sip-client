/*
File: filter.go
Description: Defines the Filter interface and filter chaining, and implements the high-pass filter and the gain control.
Authors: liraRaphael and Claude (AI)
*/

// Package filter improves telephone audio: it removes hum and noise, cancels
// the line echo and levels the volume.
package filter

import "math"

// SampleRate is the only rate the filters are tuned for, in Hz.
const SampleRate = 8000

// Filter changes a frame of samples in place. Frames may have any length, and
// the filter keeps its state between them.
type Filter interface {
	Process(frame []int16)
}

// flusher is a filter that holds audio back and can release it at the end.
type flusher interface {
	// latency is how many samples are held back.
	latency() int
}

// Chain applies filters in order.
type Chain []Filter

// Process runs every filter of the chain on frame, in order.
func (c Chain) Process(frame []int16) {
	for _, f := range c {
		f.Process(frame)
	}
}

// latency is the sum of the samples held back by the filters of the chain.
func (c Chain) latency() int {
	total := 0
	for _, f := range c {
		if held, ok := f.(flusher); ok {
			total += held.latency()
		}
	}
	return total
}

// filterFunc adapts a function to the Filter interface.
type filterFunc func([]int16)

// Process calls f on frame.
func (f filterFunc) Process(frame []int16) { f(frame) }

// clamp rounds v to the nearest sample, saturating at the 16-bit limits.
func clamp(v float64) int16 {
	return int16(math.Round(min(max(v, math.MinInt16), math.MaxInt16)))
}

// highPass is a second order Butterworth filter.
type highPass struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

// NewHighPass removes the DC offset and mains hum (50/60 Hz) below the voice
// band. A cutoff, in Hz, outside (0, SampleRate/2) means 200.
func NewHighPass(cutoff float64) Filter {
	if cutoff <= 0 || cutoff >= SampleRate/2 {
		cutoff = 200
	}
	w := 2 * math.Pi * cutoff / SampleRate
	alpha := math.Sin(w) / math.Sqrt2
	cos, a0 := math.Cos(w), 1+alpha
	return &highPass{
		b0: (1 + cos) / 2 / a0,
		b1: -(1 + cos) / a0,
		b2: (1 + cos) / 2 / a0,
		a1: -2 * cos / a0,
		a2: (1 - alpha) / a0,
	}
}

// Process applies the high-pass filter to frame in place.
func (h *highPass) Process(frame []int16) {
	for i, s := range frame {
		x := float64(s)
		y := h.b0*x + h.z1
		h.z1 = h.b1*x - h.a1*y + h.z2
		h.z2 = h.b2*x - h.a2*y
		frame[i] = clamp(y)
	}
}

// GainConfig tunes the volume control. Zero or negative fields take the
// default.
type GainConfig struct {
	Target float64 // wanted RMS (default 4000, about -18 dBFS)
	Gate   float64 // RMS below this is silence (default 200, about -44 dBFS)
	Min    float64 // lowest gain (default 0.25)
	Max    float64 // highest gain (default 4)
	// Attack and Release are how much of the way to the wanted gain is covered
	// per sample when lowering (default 0.005) and raising it (default 0.0002).
	Attack, Release float64
	// Knee is the level above which peaks are compressed (default 24000).
	Knee float64
}

// gainControl is the Filter created by NewGainControl.
type gainControl struct {
	config      GainConfig
	power, gain float64
	voice       voiceDetector
}

// NewGainControl brings speech to a steady volume. The gain is frozen while
// nobody speaks, so that background noise is not amplified.
func NewGainControl(c GainConfig) Filter {
	c.Target = positive(c.Target, 4000)
	c.Gate = positive(c.Gate, 200)
	c.Min = positive(c.Min, 0.25)
	c.Max = positive(c.Max, 4)
	c.Attack = positive(c.Attack, 0.005)
	c.Release = positive(c.Release, 0.0002)
	if c.Knee <= 0 || c.Knee >= math.MaxInt16 {
		c.Knee = 24000
	}
	return &gainControl{config: c, gain: 1, voice: newVoiceDetector(c.Gate)}
}

// positive returns v, or fallback when v is not positive.
func positive(v, fallback float64) float64 {
	if v <= 0 {
		return fallback
	}
	return v
}

// Process adjusts the volume of frame in place, compressing peaks above the knee.
func (g *gainControl) Process(frame []int16) {
	c := &g.config
	for i, s := range frame {
		x := float64(s)
		g.power += 0.005 * (x*x - g.power) // 25 ms average

		if level := math.Sqrt(g.power); g.voice.speech(x) {
			wanted := min(max(c.Target/level, c.Min), c.Max)
			rate := c.Release
			if wanted < g.gain {
				rate = c.Attack
			}
			g.gain += rate * (wanted - g.gain)
		}

		frame[i] = clamp(limit(x*g.gain, c.Knee))
	}
}

// limit compresses the peaks that would otherwise clip.
func limit(v, knee float64) float64 {
	room := math.MaxInt16 - knee
	if a := math.Abs(v); a > knee {
		return math.Copysign(knee+room*math.Tanh((a-knee)/room), v)
	}
	return v
}
