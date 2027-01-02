/*
File: modem.go
Description: Manages the serial connection with the modem: sends AT commands one at a time,
matches their responses and publishes unsolicited lines as events.
Authors: liraRaphael and Claude (AI)
*/

// Package modem talks to a Hayes/V.253 voice modem (such as the Conexant
// CX93010) over a serial port.
package modem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/liraRaphael/modem2sip-client/config"
	"github.com/liraRaphael/modem2sip-client/observability"
	"go.bug.st/serial"
	"go.uber.org/zap"
)

// Modem sends AT commands, carries voice and reports what the modem says on its
// own.
type Modem interface {
	// SendAT sends one command and returns the response lines, up to and
	// including the final result code, joined by "\n".
	SendAT(cmd []byte) (string, error)
	// SendATContext is SendAT that can be canceled. Canceling sends a character
	// to the modem, which aborts a dial or answer in progress.
	SendATContext(ctx context.Context, cmd []byte) (string, error)
	// SendRaw returns the bytes exactly as the modem sent them, echo and line
	// breaks included. On a timeout it returns what arrived.
	SendRaw(ctx context.Context, cmd []byte) (string, error)
	// SendPrompt sends a command that asks for data with "> ", such as AT+CMGS.
	SendPrompt(ctx context.Context, cmd, data []byte) (string, error)
	// StartVoice sends AT+VRX, AT+VTX or AT+VTR and switches to voice data.
	// Commands are refused until the stream is closed.
	StartVoice(ctx context.Context, cmd []byte) (VoiceStream, error)
	// Events is closed when the connection ends, by Close or by a port failure.
	Events() <-chan Event

	// Close closes the port and waits for reading to stop.
	Close() error
}

// EventType classifies a line the modem sent.
type EventType string

const (
	EventRinging      EventType = "RING"
	EventCallerID     EventType = "CALLER_ID"
	EventCallProgress EventType = "CALL_PROGRESS"
	EventUnsolicited  EventType = "UNSOLICITED"
)

// Event is a line reported by the modem and its classification.
type Event struct {
	Type EventType
	Line string
}

var (
	ErrClosed            = errors.New("modem connection is closed")
	ErrTimeout           = errors.New("modem response timeout")
	ErrVoiceActive       = errors.New("modem is carrying voice")
	logWithoutContext, _ = observability.NewLogger(config.GetConfig().LogLevel, config.GetConfig().LogFormat)
)

// resyncQuiet is how long without results means a late response is over.
const resyncQuiet = 500 * time.Millisecond

// Options tunes a connection. Zero or negative fields take the default.
type Options struct {
	// EventsBuffer is how many events may wait to be consumed before new ones
	// are dropped (default 4096).
	EventsBuffer int
	// CommandTimeout limits the wait for a command response (default 5s).
	CommandTimeout time.Duration
	// CallTimeout replaces CommandTimeout for ATD and ATA, which only finish
	// after the line negotiates (default 60s).
	CallTimeout time.Duration
	// ReadTimeout is how often a blocked read returns, so that Close is
	// noticed (default 200ms).
	ReadTimeout time.Duration
	// ReadBufferSize is the most read from the port at once (default 256).
	ReadBufferSize int
	// Logger receives every byte exchanged at debug level. Nil logs nothing.
	Logger *zap.Logger
}

// withDefaults returns a copy of o with unset fields filled in.
func (o Options) withDefaults() Options {
	if o.EventsBuffer <= 0 {
		o.EventsBuffer = 4096
	}
	if o.CommandTimeout <= 0 {
		o.CommandTimeout = 5 * time.Second
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = 60 * time.Second
	}
	if o.ReadTimeout <= 0 {
		o.ReadTimeout = 200 * time.Millisecond
	}
	if o.ReadBufferSize <= 0 {
		o.ReadBufferSize = 256
	}
	if o.Logger == nil {
		o.Logger = zap.NewNop()
	}
	return o
}

// connection is the Modem implementation over a serial port.
type connection struct {
	options Options
	log     *zap.Logger
	port    io.ReadWriteCloser
	events  chan Event
	done    chan struct{} // closed when readLoop exits
	stop    chan struct{} // closed by Close

	closeOnce sync.Once
	closeErr  error

	cmdMu   sync.Mutex // one command at a time
	writeMu sync.Mutex // one write to the port at a time
	dirty   bool       // a response may still arrive late; guarded by cmdMu

	mu      sync.Mutex // guards the fields below
	pending *pending   // non-nil while a command is waiting
	voice   *voiceStream
}

// pending is a command waiting for its final result code.
type pending struct {
	command string
	lines   []string
	raw     []byte
	done    chan result // nil once delivered
	prompt  chan struct{}
	drain   chan struct{} // set while discarding late responses
	start   *voiceStream  // becomes active on CONNECT
	final   bool
}

// result is a command response, as joined lines and as raw bytes.
type result struct{ text, raw string }

// Open opens the serial port and starts reading from it.
func Open(portName string, mode *serial.Mode, options Options) (Modem, error) {
	options = options.withDefaults()
	options.Logger.Debug("opening serial port", zap.String("port", portName), zap.Any("mode", mode))
	port, err := serial.Open(portName, mode)
	if err != nil {
		return nil, fmt.Errorf("open modem %s: %w", portName, err)
	}
	if err := port.SetReadTimeout(options.ReadTimeout); err != nil {
		port.Close()
		return nil, fmt.Errorf("configure modem %s: %w", portName, err)
	}
	return newConnection(port, options), nil
}

// New talks to a modem over an already open port, whose reads must return
// periodically or fail once it is closed.
func New(port io.ReadWriteCloser, options Options) Modem {
	return newConnection(port, options)
}

// newConnection builds a connection over port and starts its read loop.
func newConnection(port io.ReadWriteCloser, options Options) *connection {
	options = options.withDefaults()
	c := &connection{
		options: options,
		log:     options.Logger,
		port:    port,
		events:  make(chan Event, options.EventsBuffer),
		done:    make(chan struct{}),
		stop:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// Events returns the channel of modem events.
func (c *connection) Events() <-chan Event {
	return c.events
}

// Close closes the port and waits for the read loop to exit. It is safe to
// call more than once.
func (c *connection) Close() error {
	c.closeOnce.Do(func() {
		c.log.Debug("closing modem connection")
		close(c.stop)
		c.closeErr = c.port.Close()
	})
	<-c.done
	return c.closeErr
}

// SendAT sends cmd and returns the response lines.
func (c *connection) SendAT(cmd []byte) (string, error) {
	return c.SendATContext(context.Background(), cmd)
}

// SendATContext is SendAT that canceling ctx aborts.
func (c *connection) SendATContext(ctx context.Context, cmd []byte) (string, error) {
	r, err := c.execute(ctx, string(cmd), nil)
	if err != nil {
		return "", err
	}
	return r.text, nil
}

// SendRaw sends cmd and returns the response bytes unmodified.
func (c *connection) SendRaw(ctx context.Context, cmd []byte) (string, error) {
	r, err := c.execute(ctx, string(cmd), nil)
	return r.raw, err
}

// SendPrompt sends cmd and, after the "> " prompt, data followed by Ctrl-Z.
func (c *connection) SendPrompt(ctx context.Context, cmd, data []byte) (string, error) {
	r, err := c.execute(ctx, string(cmd), data)
	if err != nil {
		return "", err
	}
	return r.text, nil
}

// closed reports whether Close was called or the read loop has exited.
func (c *connection) closed() bool {
	select {
	case <-c.stop:
		return true
	case <-c.done:
		return true
	default:
		return false
	}
}

// write sends bytes to the port, logging them unless they are voice.
func (c *connection) write(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.port.Write(b)
	return err
}

// send logs b according to command and writes it to the port.
func (c *connection) send(command string, b []byte) error {
	c.log.Debug("modem data sent",
		zap.String("entity", "modem"),
		zap.String("command", command),
		zap.String("raw_command", command),
		zap.String("raw_bytes", string(b)),
		zap.Int("bytes", len(b)))
	return c.write(b)
}

// acquire locks the command channel and clears late responses.
func (c *connection) acquire() error {
	c.cmdMu.Lock()
	c.mu.Lock()
	voice := c.voice
	c.mu.Unlock()
	switch {
	case c.closed():
		c.cmdMu.Unlock()
		return ErrClosed
	case voice != nil:
		c.cmdMu.Unlock()
		return ErrVoiceActive
	}
	if c.dirty {
		c.resync()
	}
	return nil
}

// resync sends a harmless command and discards results until the modem is
// quiet, so a late response is not taken as the answer to the next command.
func (c *connection) resync() {
	c.log.Debug("resynchronizing after a lost response")
	drain := make(chan struct{}, 8)
	c.setPending(&pending{command: "AT", drain: drain})
	defer c.setPending(nil)

	if err := c.send("AT", []byte("AT\r")); err != nil {
		return
	}
	limit := time.After(c.options.CommandTimeout)
	quiet := c.options.CommandTimeout
	for {
		select {
		case <-drain:
			quiet = min(resyncQuiet, c.options.CommandTimeout)
		case <-time.After(quiet):
			c.dirty = false
			return
		case <-limit:
			return
		case <-c.done:
			return
		}
	}
}

// setPending sets the command waiting for a response; nil clears it.
func (c *connection) setPending(p *pending) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = p
}

// execute runs command and waits for its final result, writing data when the
// modem prompts for it. It handles timeouts and cancellation through ctx. The
// debug logs show the command and its response as they are, numbers included;
// ATD and ATA wait for CallTimeout, the others for
// CommandTimeout.
func (c *connection) execute(ctx context.Context, command string, data []byte) (result, error) {
	if err := c.acquire(); err != nil {
		return result{}, err
	}
	defer c.cmdMu.Unlock()

	p := &pending{command: command, done: make(chan result, 1)}
	if data != nil {
		p.prompt = make(chan struct{}, 1)
	}
	done, prompt := p.done, p.prompt
	c.setPending(p)
	defer c.setPending(nil)

	start := time.Now()
	log := c.log.With(zap.String("command", command))
	// Only "\r": any extra character, such as "\n", can abort ATD and ATA.
	if err := c.send(command, []byte(command+"\r")); err != nil {
		return result{}, fmt.Errorf("write %q: %w", command, err)
	}

	timeout := c.options.CommandTimeout
	if upper := strings.ToUpper(command); strings.HasPrefix(upper, "ATD") || upper == "ATA" {
		timeout = c.options.CallTimeout
	}
	log.Debug("waiting for modem response", zap.Duration("timeout", timeout))
	expired := time.After(timeout)
	canceled, aborted := ctx.Done(), false

	for {
		select {
		case <-prompt:
			prompt = nil
			if err := c.send(command, append(append([]byte{}, data...), 0x1A)); err != nil {
				return result{}, fmt.Errorf("write data of %q: %w", command, err)
			}
			log.Debug("prompt received")
		case r := <-done:
			log.Debug("modem response received",
				zap.String("raw_response", r.text),
				zap.String("raw_result", r.raw),
				zap.Bool("has_response", r.text != ""),
				zap.Duration("duration", time.Since(start)))
			if aborted {
				return r, ctx.Err()
			}
			return r, nil
		case <-c.done:
			log.Debug("Closed")
			return result{}, ErrClosed
		case <-canceled:
			// Any character aborts a command in progress (V.250 5.6.1).
			log.Debug("aborting modem command", zap.Error(ctx.Err()))
			canceled, aborted = nil, true
			if err := c.send(command, []byte("\r")); err != nil {
				return result{}, err
			}
			expired = time.After(c.options.CommandTimeout)
		case <-expired:
			c.dirty = true
			c.mu.Lock()
			partial := string(p.raw)
			c.mu.Unlock()
			log.Warn("modem response timed out",
				zap.Duration("duration", time.Since(start)))
			if aborted {
				return result{raw: partial}, ctx.Err()
			}
			return result{raw: partial}, ErrTimeout
		}
	}
}

// readLoop splits the serial stream into lines, or decodes voice data, until
// the port fails or closes.
func (c *connection) readLoop() {
	defer close(c.events)
	defer close(c.done)
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.voice != nil {
			c.voice.finish()
		}
	}()

	buf := make([]byte, c.options.ReadBufferSize)
	var line []byte
	for {
		n, err := c.port.Read(buf) // n == 0 with a nil error is a read timeout
		if n > 0 {
			c.consume(buf[:n], &line)
		}
		c.log.Debug("modem read",
			zap.String("entity", "modem"),
			zap.String("raw_data", string(buf[:n])),
			zap.Int("bytes", n),
			zap.Error(err))
		if err != nil {
			c.log.Info("modem read loop stopped", zap.String("entity", "modem"), zap.Bool("closed", c.closed()), zap.Error(err))
			if !c.closed() {
				c.log.Error("serial port read failed",
					zap.Error(err),
					zap.String("entity", "modem"))
			}
			return
		}
		select {
		case <-c.stop:
			c.log.Info("modem read loop stopped", zap.String("entity", "modem"), zap.Bool("closed", true), zap.String("reason", "Close called"))
			return
		default:
		}
	}
}

// consume processes received bytes, either as voice data or as text; line
// keeps the partial line between calls. Its debug log shows the bytes as they
// are, so the response to ATD or ATA is logged in full.
func (c *connection) consume(data []byte, line *[]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) > 0 || (line != nil && len(*line) > 0) {
		c.log.Debug("modem data received",
			zap.String("entity", "modem"),
			zap.String("raw_data", string(data)),
			zap.Int("bytes", len(data)))
	}
	if v := c.voice; v != nil && v.receiving() {
		// In receive mode the data is read as audio, so a RING or a call result in
		// it is not an event. Logged, so that a missing RING is not silent.
		for _, word := range []string{"RING", "NO CARRIER", "BUSY"} {
			if strings.Contains(string(data), word) {
				c.log.Warn("line text arrived during voice mode and was not read as an event",
					zap.String("entity", "modem"),
					zap.String("text", word))
			}
		}
	}

	for i := 0; i < len(data); i++ {
		b := data[i]
		if v := c.voice; v != nil && v.receiving() {
			// The "\n" of the CONNECT line is not audio.
			if v.skipLF {
				v.skipLF = false
				if b == '\n' {
					continue
				}
			}
			i += v.decode(data[i:]) - 1
			if v.ended {
				c.voice = nil
				c.log.Info("modem back to command mode", zap.String("entity", "modem"), zap.String("mode", v.mode), zap.Int("rx_bytes", v.rxBytes))
				*line = (*line)[:0]
			}
			continue
		}
		if v := c.voice; v != nil && v.transmitting() && v.decodeCode(b) {
			continue
		}

		p := c.pending
		if p != nil && p.done != nil {
			p.raw = append(p.raw, b)
		}
		if b != '\r' && b != '\n' {
			*line = append(*line, b)
			if p != nil && p.prompt != nil && len(*line) == 1 && b == '>' {
				p.prompt <- struct{}{}
				p.prompt = nil
				*line = (*line)[:0]
			}
			continue
		}
		if text := strings.TrimSpace(string(*line)); text != "" {
			c.handleLine(text)
		}
		*line = (*line)[:0]
		if p != nil && p.final {
			// Take the rest of the line break before answering.
			for b == '\r' && i+1 < len(data) && data[i+1] == '\n' {
				i++
				p.raw = append(p.raw, '\n')
				if c.voice != nil {
					c.voice.skipLF = false
				}
				break
			}
			c.deliver(p)
		}
	}
}

// deliver must be called with mu held.
func (c *connection) deliver(p *pending) {
	p.final = false
	if p.done != nil {
		p.done <- result{text: strings.Join(p.lines, "\n"), raw: string(p.raw)}
		p.done = nil
	}
}

// isFinal reports whether line is a final result code.
func isFinal(line string) bool {
	return line == "OK" || line == "VCON" || strings.HasPrefix(line, "ERROR") ||
		strings.HasPrefix(line, "+CME ERROR") || strings.HasPrefix(line, "+CMS ERROR")
}

// handleLine routes a line to the waiting command, to the events, or to both.
// It must be called with mu held.
func (c *connection) handleLine(line string) {
	eventType := classifyEvent(line)
	p := c.pending
	waiting := p != nil && (p.done != nil || p.drain != nil)
	final := eventType == EventCallProgress || isFinal(line)
	c.log.Debug("modem line parsed",
		zap.String("entity", "modem"),
		zap.String("event_type", string(eventType)),
		zap.String("raw_line", line),
		zap.Bool("waiting", waiting),
		zap.Bool("final", final))

	if eventType == EventRinging {
		c.log.Info("RING line received",
			zap.String("entity", "modem"),
			zap.Bool("waiting", waiting),
			zap.Bool("voice", c.voice != nil),
			zap.String("raw_line", line))
	}
	// Call progress is both news about the line and the result of ATD/ATA.
	if eventType != EventUnsolicited || !waiting {
		c.publish(Event{Type: eventType, Line: line})
	}
	if c.voice != nil && c.voice.transmitting() && isFinal(line) && !waiting {
		c.voice.finish()
		c.voice = nil
		return
	}
	if !waiting || eventType == EventRinging || eventType == EventCallerID || line == p.command {
		return // line == p.command is the modem echo
	}
	if p.drain != nil {
		if final {
			select {
			case p.drain <- struct{}{}:
			default:
			}
		}
		return
	}

	p.lines = append(p.lines, line)
	if !final {
		return
	}
	p.final = true
	if p.start != nil && strings.HasPrefix(line, "CONNECT") {
		c.voice, p.start = p.start, nil
		c.voice.skipLF = true
		c.log.Info("voice mode entered", zap.String("entity", "modem"), zap.String("command", p.command), zap.String("mode", c.voice.mode))
	}
}

// classifyEvent returns the event type of a modem line. It logs each step at
// debug level, so that a line can be followed from the text to its type.
func classifyEvent(line string) EventType {
	log := logWithoutContext
	log.Debug(fmt.Sprintf("Classify Event %s", line), zap.Any("line", line))
	// The CX93010 sends caller ID as "NMBR = 123"; others omit the spaces.
	if key, _, found := strings.Cut(line, "="); found {
		log.Debug(fmt.Sprintf("Key found in classify Event %s", line), zap.Any("key", key))
		switch strings.TrimSpace(key) {
		case "DATE", "TIME", "NMBR", "NAME":
			log.Debug(fmt.Sprintf("Caller ID event found %s", line), zap.String("line", line))
			return EventCallerID
		}
	}

	switch word, _, _ := strings.Cut(line, " "); {
	case word == "RING":
		log.Debug("RING event found", zap.String("line", line))
		return EventRinging
	case word == "CONNECT", line == "NO CARRIER", line == "BUSY",
		line == "NO ANSWER", line == "NO DIALTONE":
		log.Debug(fmt.Sprintf("Call progress event found %s", line), zap.String("line", line), zap.String("word", word))
		return EventCallProgress
	default:
		log.Debug("Unknown event", zap.String("line", line))
		return EventUnsolicited
	}
}

// publish queues event, dropping it if the buffer is full.
func (c *connection) publish(event Event) {
	select {
	case c.events <- event:
		c.log.Debug("modem event published",
			zap.String("entity", "modem"),
			zap.String("event_type", string(event.Type)),
			zap.String("raw_line", event.Line),
			zap.Int("queued", len(c.events)))
	default: // never stall the read loop on a slow consumer
		c.log.Warn("modem event dropped: buffer full", zap.String("line", event.Line))
	}
}
