/*
File: echo.go
Description: Cancels the line echo with a two-path NLMS adaptive filter, adjusting the delay and optionally suppressing the residual echo.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"go.uber.org/zap"
)

// EchoCanceller removes from the received audio the echo of what was sent. An
// analog line leaks part of the transmitted signal back through the hybrid.
//
// It is an NLMS adaptive filter with two paths: the background filter always
// adapts, and is copied to the foreground one, which produces the output, only
// while it does better. When both sides talk at once the background diverges
// and the foreground stays as it was.
type EchoCanceller struct {
	mu        sync.Mutex // guards reference and delay
	reference []int16    // sent and not yet matched with received audio
	delay     int
	backlog   int // most reference kept while nothing is being received
	step      float64

	// The fields below belong to Process.
	foreground, background []float64
	history                []float64 // last sent samples, stored twice to avoid wrapping
	pos                    int
	energy                 float64 // sum of the squares in history

	inPower, forePower, backPower float64

	estimator *delayEstimator // nil: the delay is fixed
	// held delays what the estimator receives, so it can also find a delay
	// shorter than the current one.
	held     []float64
	heldAt   int
	suppress bool
	estPower float64       // of the echo estimate
	noise    voiceDetector // its floor is the line noise, for comfort noise
	gain     float64       // of the residual suppressor
	log      *zap.Logger
}

// EchoConfig tunes the echo canceller.
type EchoConfig struct {
	// Delay is the time between a sample being read from Send and its echo
	// showing up in Receive, spent in serial and modem buffers. Underestimate
	// it: the canceller covers Tail after this delay, but nothing before.
	Delay time.Duration
	// Tail is the length of the echo path (default 64ms).
	Tail time.Duration
	// Step is the adaptation speed, in (0, 2) (default 0.3).
	Step float64
	// Backlog bounds the reference kept while nothing is being received
	// (default 1s).
	Backlog time.Duration
	// AutoDelay measures the delay during the call, up to MaxDelay (default
	// 500ms). Delay is then only the starting point.
	AutoDelay bool
	MaxDelay  time.Duration
	// Suppress mutes what is left of the echo while only the far side is heard,
	// and fills the gap with noise like that of the line.
	Suppress bool
	// Logger receives delay estimates at debug level. Nil logs nothing.
	Logger *zap.Logger
}

// NewEchoCanceller creates a canceller for one call.
func NewEchoCanceller(c EchoConfig) *EchoCanceller {
	if c.Tail <= 0 {
		c.Tail = 64 * time.Millisecond
	}
	if c.Step <= 0 || c.Step >= 2 {
		c.Step = 0.3
	}
	if c.Backlog <= 0 {
		c.Backlog = time.Second
	}
	if c.MaxDelay <= 0 {
		c.MaxDelay = 500 * time.Millisecond
	}
	if c.Logger == nil {
		c.Logger = zap.NewNop()
	}
	delay, tail := samples(c.Delay), max(samples(c.Tail), 1)
	e := &EchoCanceller{
		delay:      delay,
		backlog:    samples(c.Backlog),
		step:       c.Step,
		reference:  make([]int16, delay),
		foreground: make([]float64, tail),
		background: make([]float64, tail),
		history:    make([]float64, 2*tail),
		suppress:   c.Suppress,
		gain:       1,
		noise:      newVoiceDetector(0),
		log:        c.Logger,
	}
	if c.AutoDelay {
		e.estimator = newDelayEstimator(samples(c.MaxDelay), c.Logger)
		e.held = make([]float64, delayLookBack)
	}
	return e
}

// Reference records audio sent to the line. It does not change the frame.
func (e *EchoCanceller) Reference(frame []int16) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// After a pause the queue has drained: restore the delay.
	if missing := e.delay - len(e.reference); missing > 0 {
		e.reference = append(e.reference, make([]int16, missing)...)
	}
	e.reference = append(e.reference, frame...)
	if extra := len(e.reference) - e.delay - e.backlog; extra > 0 {
		e.reference = e.reference[extra:]
	}
}

// Process removes the echo from audio received from the line.
func (e *EchoCanceller) Process(frame []int16) {
	sent := make([]int16, len(frame)) // silence where nothing was sent
	e.mu.Lock()
	e.reference = e.reference[copy(sent, e.reference):]
	delay := e.delay
	e.mu.Unlock()

	for i, s := range frame {
		if e.estimator != nil {
			// The estimator needs the sent audio before the current delay is
			// applied: what is at sent[i] was sent delay samples ago.
			late := e.held[e.heldAt]
			e.held[e.heldAt] = float64(s)
			e.heldAt = (e.heldAt + 1) % len(e.held)
			if found, ok := e.estimator.add(float64(sent[i]), late); ok {
				e.adjust(delay + found - delayLookBack)
			}
		}
		frame[i] = e.cancel(float64(s), float64(sent[i]))
	}
}

// adjust moves the delay when the echo is outside what the filter covers.
func (e *EchoCanceller) adjust(echo int) {
	e.mu.Lock()
	defer e.mu.Unlock()

	offset := echo - e.delay // position of the echo inside the filter
	if offset >= 0 && offset < len(e.foreground)*3/4 {
		return
	}
	delay := max(0, echo-delayMargin)
	if delay == e.delay {
		return
	}
	e.log.Info("echo delay changed", zap.Int("from_samples", e.delay), zap.Int("to_samples", delay))
	if change := delay - e.delay; change > 0 {
		e.reference = append(make([]int16, change), e.reference...)
	} else {
		e.reference = e.reference[min(-change, len(e.reference)):]
	}
	e.delay = delay
	clear(e.foreground)
	clear(e.background)
}

// cancel adapts the filters with one pair of samples and returns in with the estimated echo removed.
func (e *EchoCanceller) cancel(in, sent float64) int16 {
	const (
		smoothing = 0.004 // 30 ms average
		// Keeps the adaptation stable when little is being sent.
		regularization = 1e4
	)

	n := len(e.foreground)
	if e.pos--; e.pos < 0 {
		e.pos = n - 1
	}
	old := e.history[e.pos]
	e.energy = max(0, e.energy+sent*sent-old*old)
	e.history[e.pos], e.history[e.pos+n] = sent, sent
	x := e.history[e.pos : e.pos+n] // newest first

	var fore, back float64
	for k, v := range x {
		fore += e.foreground[k] * v
		back += e.background[k] * v
	}
	foreError, backError := in-fore, in-back

	g := e.step * backError / (e.energy + regularization*float64(n))
	for k, v := range x {
		e.background[k] += g * v
	}

	e.inPower += smoothing * (in*in - e.inPower)
	e.forePower += smoothing * (foreError*foreError - e.forePower)
	e.backPower += smoothing * (backError*backError - e.backPower)
	e.estPower += smoothing * (fore*fore - e.estPower)

	// Without something being sent there is no echo to learn from.
	sending := e.energy > regularization*float64(n)
	if sending {
		switch {
		case e.backPower < 0.8*e.forePower && e.backPower < 0.8*e.inPower:
			copy(e.foreground, e.background)
			e.forePower = e.backPower
		case e.backPower > 4*e.forePower:
			copy(e.background, e.foreground)
			e.backPower = e.forePower
		}
	}

	// A wrong foreground filter must not add more than it removes.
	out := foreError
	if e.forePower > e.inPower {
		out = in
	}
	if e.suppress {
		out = e.residual(out, sending)
	}
	return clamp(out)
}

const comfortLimit = 100 // RMS

// residual mutes what the linear filter could not remove, when the received
// audio is nearly all echo, meaning nobody is speaking on this side.
func (e *EchoCanceller) residual(out float64, sending bool) float64 {
	e.noise.speech(out) // only to follow the noise floor
	wanted := 1.0
	// 10 dB of echo removed and the estimate explaining the input.
	if sending && e.forePower < 0.1*e.inPower && e.estPower > 0.5*e.inPower {
		wanted = 0.05
	}
	e.gain += 0.01 * (wanted - e.gain)
	// Bounded, so that residual echo is never played back as "noise".
	comfort := (rand.Float64()*2 - 1) * math.Sqrt(3*min(e.noise.floor, comfortLimit*comfortLimit))
	return out*e.gain + comfort*(1-e.gain)
}
