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

	// EchoDelay is the time between a sample being read from Send and its echo
	// showing up in Receive, spent in serial and modem buffers. Underestimate
	// it: the canceller covers EchoTail after this delay, but nothing before.
	EchoDelay time.Duration
	// EchoTail is the length of the echo path. Zero means 64 ms.
	EchoTail time.Duration

	DisableEchoCanceller  bool
	DisableNoiseReduction bool
	DisableGainControl    bool
}

type call struct {
	format        Format
	receive, send Filter
}

// NewCall creates the filters of one call. They learn the line as the call
// goes, so a Call must not be reused.
func NewCall(c Config) Call {
	if c.EchoTail <= 0 {
		c.EchoTail = 64 * time.Millisecond
	}

	// Each direction has its own filters, since they keep state.
	receive := Chain{NewHighPass()}
	send := Chain{NewHighPass()}

	var echo *EchoCanceller
	if !c.DisableEchoCanceller {
		echo = NewEchoCanceller(samples(c.EchoDelay), samples(c.EchoTail))
		receive = append(receive, echo)
	}
	if !c.DisableNoiseReduction {
		receive = append(receive, NewNoiseSuppressor())
		send = append(send, NewNoiseSuppressor())
	}
	if !c.DisableGainControl {
		receive = append(receive, NewGainControl())
		send = append(send, NewGainControl())
	}
	if echo != nil {
		// Last, so the reference is exactly what goes to the line.
		send = append(send, filterFunc(echo.Reference))
	}

	return &call{format: c.Format, receive: receive, send: send}
}

func (c *call) Receive(line io.Reader) io.Reader { return NewReader(line, c.format, c.receive) }

func (c *call) Send(remote io.Reader) io.Reader { return NewReader(remote, c.format, c.send) }

func samples(d time.Duration) int {
	return max(0, int(d*SampleRate/time.Second))
}
