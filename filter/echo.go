package filter

import "sync"

// EchoCanceller removes from the received audio the echo of what was sent. An
// analog line leaks part of the transmitted signal back through the hybrid.
//
// It is an NLMS adaptive filter with two paths: the background filter always
// adapts, and is copied to the foreground one, which produces the output, only
// while it does better. When both sides talk at once the background diverges
// and the foreground stays as it was.
type EchoCanceller struct {
	mu        sync.Mutex // guards reference
	reference []int16    // sent and not yet matched with received audio
	delay     int

	// The fields below belong to Process.
	foreground, background []float64
	history                []float64 // last sent samples, stored twice to avoid wrapping
	pos                    int
	energy                 float64 // sum of the squares in history

	inPower, forePower, backPower float64
}

// maxBacklog bounds the reference kept while nothing is being received.
const maxBacklog = SampleRate

// NewEchoCanceller takes, in samples, the fixed delay before the echo starts and
// the length of the echo path.
func NewEchoCanceller(delay, tail int) *EchoCanceller {
	tail = max(tail, 1)
	return &EchoCanceller{
		delay:      max(delay, 0),
		reference:  make([]int16, max(delay, 0)),
		foreground: make([]float64, tail),
		background: make([]float64, tail),
		history:    make([]float64, 2*tail),
	}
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
	if extra := len(e.reference) - e.delay - maxBacklog; extra > 0 {
		e.reference = e.reference[extra:]
	}
}

// Process removes the echo from audio received from the line.
func (e *EchoCanceller) Process(frame []int16) {
	sent := make([]int16, len(frame)) // silence where nothing was sent
	e.mu.Lock()
	e.reference = e.reference[copy(sent, e.reference):]
	e.mu.Unlock()

	for i, s := range frame {
		frame[i] = e.cancel(float64(s), float64(sent[i]))
	}
}

func (e *EchoCanceller) cancel(in, sent float64) int16 {
	const (
		step      = 0.3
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

	g := step * backError / (e.energy + regularization*float64(n))
	for k, v := range x {
		e.background[k] += g * v
	}

	e.inPower += smoothing * (in*in - e.inPower)
	e.forePower += smoothing * (foreError*foreError - e.forePower)
	e.backPower += smoothing * (backError*backError - e.backPower)

	// Without something being sent there is no echo to learn from.
	if e.energy > regularization*float64(n) {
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
	if e.forePower > e.inPower {
		return clamp(in)
	}
	return clamp(foreError)
}
