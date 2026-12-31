/*
File: noise.go
Description: Reduces steady background noise with a windowed spectral Wiener filter, and provides the FFT used by the package.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"math"
	"math/cmplx"
	"time"
)

const (
	windowSize = 256 // 32 ms
	hopSize    = windowSize / 2
	bins       = windowSize/2 + 1
)

// NoiseConfig tunes the noise suppressor. Zero or negative fields take the
// default.
type NoiseConfig struct {
	// GainFloor is the most a frequency is attenuated, as a factor up to 1
	// (default 0.15, -16 dB; removing more sounds artificial).
	GainFloor float64
	// Bias corrects the minimum, which underestimates the average noise
	// (default 3).
	Bias float64
	// Window is how far back the quietest level is searched, long enough to
	// include a pause in speech (default 1.5s).
	Window time.Duration
	// KeepTones leaves signalling tones and music untouched, which would
	// otherwise count as noise for being steady.
	KeepTones bool
}

// noiseSuppressor is the Filter created by NewNoiseSuppressor.
type noiseSuppressor struct {
	gainFloor, bias  float64
	minimumHops      int
	window           [windowSize]float64
	input            []float64 // not yet processed, after the previous hop
	overlap          [hopSize]float64
	output           []int16
	smooth, clean    [bins]float64
	minimum, current [bins]float64
	hops             int
	keepTones        bool
	tone             int // consecutive tonal windows
}

// NewNoiseSuppressor reduces steady background noise, such as hiss, by
// attenuating the frequencies that carry little besides it. It delays the audio
// by 32 ms. Long steady tones count as noise too.
func NewNoiseSuppressor(c NoiseConfig) Filter {
	if c.Window <= 0 {
		c.Window = 1500 * time.Millisecond
	}
	s := &noiseSuppressor{
		gainFloor:   min(positive(c.GainFloor, 0.15), 1),
		bias:        positive(c.Bias, 3),
		minimumHops: max(1, (samples(c.Window)+hopSize/2)/hopSize),
		input:       make([]float64, hopSize),
		output:      make([]int16, hopSize),
		keepTones:   c.KeepTones,
	}
	for i := range s.window {
		// Square root Hann: applied twice, overlapping windows add up to 1.
		s.window[i] = math.Sin(math.Pi * float64(i) / windowSize)
	}
	return s
}

// Process replaces frame with denoised audio, delayed by the analysis window.
func (s *noiseSuppressor) Process(frame []int16) {
	for _, v := range frame {
		s.input = append(s.input, float64(v))
	}
	for len(s.input) >= windowSize {
		s.processWindow()
		s.input = s.input[hopSize:]
	}
	s.output = s.output[copy(frame, s.output):]
}

// processWindow filters the next window of input and appends one hop of audio to the output.
func (s *noiseSuppressor) processWindow() {
	var spectrum [windowSize]complex128
	for i := range spectrum {
		spectrum[i] = complex(s.input[i]*s.window[i], 0)
	}
	fft(spectrum[:], false)

	// A tone keeps nearly all its energy in two narrow peaks for a while.
	if s.keepTones && tonal(spectrum[:bins]) {
		s.tone++
	} else {
		s.tone = 0
	}
	keep := s.tone >= 4

	for k := range bins {
		power := real(spectrum[k])*real(spectrum[k]) + imag(spectrum[k])*imag(spectrum[k])

		if s.hops == 0 {
			s.smooth[k], s.minimum[k], s.current[k] = power, power, power
		}
		if keep {
			// Neither attenuate the tone nor learn it as noise.
			s.clean[k] = power
			continue
		}
		s.smooth[k] = 0.8*s.smooth[k] + 0.2*power
		s.minimum[k] = min(s.minimum[k], s.smooth[k])
		s.current[k] = min(s.current[k], s.smooth[k])
		if s.hops%s.minimumHops == s.minimumHops-1 {
			s.minimum[k], s.current[k] = s.current[k], s.smooth[k]
		}
		noise := s.bias*s.minimum[k] + 1

		// Wiener gain with a decision-directed estimate of the signal to noise
		// ratio, which avoids "musical" artifacts.
		ratio := 0.98*s.clean[k]/noise + 0.02*max(power/noise-1, 0)
		gain := max(ratio/(1+ratio), s.gainFloor)
		s.clean[k] = gain * gain * power

		spectrum[k] *= complex(gain, 0)
		if k > 0 && k < windowSize/2 {
			spectrum[windowSize-k] = cmplx.Conj(spectrum[k])
		}
	}
	s.hops++
	fft(spectrum[:], true)

	for i := range hopSize {
		s.output = append(s.output, clamp(s.overlap[i]+real(spectrum[i])*s.window[i]))
		s.overlap[i] = real(spectrum[hopSize+i]) * s.window[hopSize+i]
	}
}

// latency is the delay added to the audio.
func (s *noiseSuppressor) latency() int { return windowSize }

// tonal reports whether two narrow peaks hold 90% of the energy.
func tonal(spectrum []complex128) bool {
	var power [bins]float64
	var total float64
	for k, v := range spectrum {
		power[k] = real(v)*real(v) + imag(v)*imag(v)
		total += power[k]
	}
	if total < windowSize*windowSize*50*50/8 { // near silence
		return false
	}
	var held float64
	for range 2 {
		peak := 0
		for k := range power {
			if power[k] > power[peak] {
				peak = k
			}
		}
		for k := max(0, peak-2); k <= min(bins-1, peak+2); k++ {
			held += power[k]
			power[k] = 0
		}
	}
	return held > 0.9*total
}

// fft is an in place radix-2 transform; len(x) must be a power of two.
func fft(x []complex128, inverse bool) {
	n := len(x)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j |= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}

	sign := -1.0
	if inverse {
		sign = 1
	}
	for size := 2; size <= n; size <<= 1 {
		root := cmplx.Rect(1, sign*2*math.Pi/float64(size))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := range size / 2 {
				a, b := x[start+k], x[start+k+size/2]*w
				x[start+k], x[start+k+size/2] = a+b, a-b
				w *= root
			}
		}
	}

	if inverse {
		for i := range x {
			x[i] /= complex(float64(n), 0)
		}
	}
}
