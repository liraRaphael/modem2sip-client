/*
File: delay.go
Description: Estimates the delay of the line echo by correlating the sent and received audio, so the echo canceller can follow it during a call.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"fmt"
	"math"
	"math/cmplx"

	"go.uber.org/zap"
)

// The echo delay is found by correlating what was sent with what came back.
// Repeating the search during the call also follows the drift between the
// clocks of the modem and of Asterisk, and samples lost on the serial line.
const (
	delayWindow = 8192 // about 1 s of received audio per estimate
	delaySize   = 16384
	// The peak must stand this far above the mean correlation to be trusted.
	delayConfidence = 8
	// The delay is set this far before the peak, inside the filter's tail.
	delayMargin = 40 // 5 ms
	// How much shorter than the current delay an echo may be and be found.
	delayLookBack = 800 // 100 ms
)

// delayEstimator accumulates windows of sent and received audio to measure the echo delay.
type delayEstimator struct {
	maxDelay int
	sent     []float64 // delayWindow+maxDelay samples, newest last
	received []float64 // delayWindow samples
	filled   int
	log      *zap.Logger
}

// newDelayEstimator searches delays up to maxDelay samples plus delayLookBack, limited by the FFT size.
func newDelayEstimator(maxDelay int, log *zap.Logger) *delayEstimator {
	maxDelay += delayLookBack
	maxDelay = min(maxDelay, delaySize-delayWindow)
	return &delayEstimator{
		maxDelay: maxDelay,
		sent:     make([]float64, delayWindow+maxDelay),
		received: make([]float64, delayWindow),
		log:      log,
	}
}

// add takes what was sent and received at the same time. It returns the echo
// delay, in samples, once in every window where it can be measured.
func (d *delayEstimator) add(sent, received float64) (int, bool) {
	d.sent[d.maxDelay+d.filled] = sent
	d.received[d.filled] = received
	if d.filled++; d.filled < delayWindow {
		return 0, false
	}
	delay, ok := d.estimate()
	copy(d.sent, d.sent[delayWindow:])
	d.filled = 0
	return delay, ok
}

// estimate correlates the current window using the phase transform. It reports false when too
// little was sent or the correlation peak is not clear enough.
func (d *delayEstimator) estimate() (int, bool) {
	var energy float64
	x := make([]complex128, delaySize)
	y := make([]complex128, delaySize)
	for i, v := range d.sent {
		x[i] = complex(v, 0)
		energy += v * v
	}
	if energy/float64(len(d.sent)) < 100*100 {
		return 0, false // too little was sent to leave a measurable echo
	}
	for i, v := range d.received {
		y[i] = complex(v, 0)
	}
	fft(x, false)
	fft(y, false)
	// Phase transform: keep only the phase, so that the peak of speech is as
	// sharp as that of noise.
	for i := range x {
		c := x[i] * cmplx.Conj(y[i])
		x[i] = c / complex(cmplx.Abs(c)+1e-9, 0)
	}
	fft(x, true)

	// received[n] = sent[maxDelay+n-delay], so the peak is at maxDelay-delay.
	var peak, total float64
	at := 0
	for lag := 0; lag <= d.maxDelay; lag++ {
		v := math.Abs(real(x[lag]))
		total += v
		if v > peak {
			peak, at = v, lag
		}
	}
	mean := total / float64(d.maxDelay+1)
	delay := d.maxDelay - at
	d.log.Debug("echo delay estimate",
		zap.Int("samples", delay),
		zap.Float64("confidence", peak/(mean+1e-12)),
		zap.String("raw_estimate", fmt.Sprintf("samples=%d confidence=%g", delay, peak/(mean+1e-12))))
	return delay, peak > delayConfidence*mean
}
