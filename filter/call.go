/*
File: call.go
Description: Entry point for filtering the audio of one phone call. It assembles the filter chains of both directions according to Config.
Authors: liraRaphael and Claude (AI)
*/

package filter

import (
	"io"
	"time"
)

// Call cleans the audio of one phone call, in both directions. Both streams
// carry mono PCM at SampleRate, in the Format given in Config, without the
// modem's <DLE> codes.
//
// Receive and Send may be read from different goroutines. Each must be called
// only once per Call, and both must be read in real time: the echo canceller
// pairs what was sent with what is received by counting samples.
type Call interface {
	// Receive filters the audio coming from the phone line.
	Receive(line io.Reader) io.Reader
	// Send filters the audio going to the phone line and keeps a copy of it,
	// to remove its echo from the Receive stream.
	Send(remote io.Reader) io.Reader
}

// Config selects the format and the filters. The zero value enables every
// filter for 16-bit audio.
type Config struct {
	Format Format

	// FrameDuration is the most audio filtered at once (default 20ms).
	FrameDuration time.Duration
	// HighPassCutoff is in Hz, below SampleRate/2 (default 200).
	HighPassCutoff float64

	Echo  EchoConfig
	Noise NoiseConfig
	Gain  GainConfig

	DisableEchoCanceller  bool
	DisableNoiseReduction bool
	DisableGainControl    bool
}

// call is the Call implementation, with one filter chain per direction.
type call struct {
	format        Format
	frame         time.Duration
	receive, send Filter
}

// NewCall creates the filters of one call. They learn the line as the call
// goes, so a Call must not be reused.
func NewCall(c Config) Call {
	// Each direction has its own filters, since they keep state.
	receive := Chain{NewHighPass(c.HighPassCutoff)}
	send := Chain{NewHighPass(c.HighPassCutoff)}

	var echo *EchoCanceller
	if !c.DisableEchoCanceller {
		echo = NewEchoCanceller(c.Echo)
		receive = append(receive, echo)
	}
	if !c.DisableNoiseReduction {
		receive = append(receive, NewNoiseSuppressor(c.Noise))
		send = append(send, NewNoiseSuppressor(c.Noise))
	}
	if !c.DisableGainControl {
		receive = append(receive, NewGainControl(c.Gain))
		send = append(send, NewGainControl(c.Gain))
	}
	if echo != nil {
		// Last, so the reference is exactly what goes to the line.
		send = append(send, filterFunc(echo.Reference))
	}

	return &call{format: c.Format, frame: c.FrameDuration, receive: receive, send: send}
}

// Receive implements Call, filtering audio from the line.
func (c *call) Receive(line io.Reader) io.Reader {
	return newReader(line, c.format, c.receive, c.frame)
}

// Send implements Call, filtering audio that goes to the line.
func (c *call) Send(remote io.Reader) io.Reader {
	return newReader(remote, c.format, c.send, c.frame)
}

// samples converts d to a number of samples at SampleRate, never negative.
func samples(d time.Duration) int {
	return max(0, int(d*SampleRate/time.Second))
}
