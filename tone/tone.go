/*
File: tone.go
Description: Synthesizes the call progress tones (dial tone, busy tone) from musical notes, given by MIDI note number, tempo and durations in beats.
Authors: liraRaphael and Claude (AI)
*/

// Package tone generates the sounds the gateway plays to its callers. A tone is
// a cadence: a note sounds for some beats, then silence for some beats, and the
// two repeat. The pitch follows MIDI note numbers, where A4 is 69 and sounds at
// the reference frequency, and the timing follows the tempo in beats per minute.
package tone

import (
	"math"
)

// A4 is the MIDI note number of A in the fourth octave, the reference pitch.
const A4 = 69

// Synth converts beats to samples and notes to frequencies.
type Synth struct {
	Rate      float64 // samples per second
	Reference float64 // frequency of A4, in Hz
	Tempo     float64 // beats per minute
	Level     float64 // peak amplitude of a sounding note
}

// Cadence repeats a note: it sounds for On beats, then is silent for Off beats.
type Cadence struct {
	Note int     // MIDI note number
	On   float64 // beats of sound
	Off  float64 // beats of silence
}

// Frequency returns the frequency of a MIDI note in equal temperament.
func (s Synth) Frequency(note int) float64 {
	return s.Reference * math.Pow(2, float64(note-A4)/12)
}

// Generator produces the samples of a cadence, keeping the phase between calls.
type Generator struct {
	freq   float64
	rate   float64
	level  float64
	on     int // samples of sound in each cycle
	period int // samples of a cycle
	t      int // samples produced so far
}

// Generator returns a generator for the cadence. A cadence without sound, or
// with a zero period, produces silence.
func (s Synth) Generator(c Cadence) *Generator {
	perBeat := s.Rate * 60 / s.Tempo
	on := int(math.Round(c.On * perBeat))
	off := int(math.Round(c.Off * perBeat))
	g := &Generator{freq: s.Frequency(c.Note), rate: s.Rate, level: s.Level, on: on, period: on + off}
	if s.Reference <= 0 || s.Tempo <= 0 || on <= 0 || g.period <= 0 {
		g.on, g.period = 0, 1 // silence
	}
	return g
}

// Fill writes the next samples of the cadence into out.
func (g *Generator) Fill(out []int16) {
	for i := range out {
		var v float64
		if g.t%g.period < g.on {
			v = g.level * math.Sin(2*math.Pi*g.freq*float64(g.t)/g.rate)
		}
		out[i] = int16(min(max(v, math.MinInt16), math.MaxInt16))
		g.t++
	}
}
