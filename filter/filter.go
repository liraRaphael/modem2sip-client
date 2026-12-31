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

// Chain applies filters in order.
type Chain []Filter

func (c Chain) Process(frame []int16) {
	for _, f := range c {
		f.Process(frame)
	}
}

type filterFunc func([]int16)

func (f filterFunc) Process(frame []int16) { f(frame) }

func clamp(v float64) int16 {
	return int16(math.Round(min(max(v, math.MinInt16), math.MaxInt16)))
}

// highPass is a second order Butterworth filter.
type highPass struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

// NewHighPass removes the DC offset and mains hum (50/60 Hz) below the voice
// band.
func NewHighPass() Filter {
	const cutoff = 200.0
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

func (h *highPass) Process(frame []int16) {
	for i, s := range frame {
		x := float64(s)
		y := h.b0*x + h.z1
		h.z1 = h.b1*x - h.a1*y + h.z2
		h.z2 = h.b2*x - h.a2*y
		frame[i] = clamp(y)
	}
}

const (
	gainTarget = 4000.0 // RMS, about -18 dBFS
	gainGate   = 200.0  // RMS below this is silence, about -44 dBFS
	gainMin    = 0.25
	gainMax    = 4.0
)

type gainControl struct {
	power, gain float64
}

// NewGainControl brings speech to a steady volume. The gain is frozen during
// silence, so that background noise is not amplified.
func NewGainControl() Filter {
	return &gainControl{gain: 1}
}

func (g *gainControl) Process(frame []int16) {
	for i, s := range frame {
		x := float64(s)
		g.power += 0.005 * (x*x - g.power) // 25 ms average

		if level := math.Sqrt(g.power); level > gainGate {
			wanted := min(max(gainTarget/level, gainMin), gainMax)
			rate := 0.0002 // raise slowly
			if wanted < g.gain {
				rate = 0.005 // lower quickly
			}
			g.gain += rate * (wanted - g.gain)
		}

		frame[i] = clamp(limit(x * g.gain))
	}
}

// limit compresses the peaks that would otherwise clip.
func limit(v float64) float64 {
	const knee = 24000.0
	const room = math.MaxInt16 - knee
	if a := math.Abs(v); a > knee {
		return math.Copysign(knee+room*math.Tanh((a-knee)/room), v)
	}
	return v
}
