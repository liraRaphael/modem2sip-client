package filter

import (
	"math"
	"math/cmplx"
)

const (
	windowSize = 256 // 32 ms
	hopSize    = windowSize / 2
	bins       = windowSize/2 + 1

	// The noise is the quietest level seen in the last 1 to 2 windows of this
	// many hops (about 1.5 s), long enough to include a pause in speech.
	minimumHops = 94
	noiseBias   = 3.0  // the minimum underestimates the average noise
	gainFloor   = 0.15 // -16 dB; removing more sounds artificial
)

type noiseSuppressor struct {
	window           [windowSize]float64
	input            []float64 // not yet processed, after the previous hop
	overlap          [hopSize]float64
	output           []int16
	smooth, clean    [bins]float64
	minimum, current [bins]float64
	hops             int
}

// NewNoiseSuppressor reduces steady background noise, such as hiss, by
// attenuating the frequencies that carry little besides it. It delays the audio
// by 32 ms. Long steady tones count as noise too.
func NewNoiseSuppressor() Filter {
	s := &noiseSuppressor{
		input:  make([]float64, hopSize),
		output: make([]int16, hopSize),
	}
	for i := range s.window {
		// Square root Hann: applied twice, overlapping windows add up to 1.
		s.window[i] = math.Sin(math.Pi * float64(i) / windowSize)
	}
	return s
}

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

func (s *noiseSuppressor) processWindow() {
	var spectrum [windowSize]complex128
	for i := range spectrum {
		spectrum[i] = complex(s.input[i]*s.window[i], 0)
	}
	fft(spectrum[:], false)

	for k := range bins {
		power := real(spectrum[k])*real(spectrum[k]) + imag(spectrum[k])*imag(spectrum[k])

		if s.hops == 0 {
			s.smooth[k], s.minimum[k], s.current[k] = power, power, power
		}
		s.smooth[k] = 0.8*s.smooth[k] + 0.2*power
		s.minimum[k] = min(s.minimum[k], s.smooth[k])
		s.current[k] = min(s.current[k], s.smooth[k])
		if s.hops%minimumHops == minimumHops-1 {
			s.minimum[k], s.current[k] = s.current[k], s.smooth[k]
		}
		noise := noiseBias*s.minimum[k] + 1

		// Wiener gain with a decision-directed estimate of the signal to noise
		// ratio, which avoids "musical" artifacts.
		ratio := 0.98*s.clean[k]/noise + 0.02*max(power/noise-1, 0)
		gain := max(ratio/(1+ratio), gainFloor)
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
