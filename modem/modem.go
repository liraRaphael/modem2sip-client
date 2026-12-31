// Package modem talks to a Hayes/V.253 voice modem (such as the Conexant
// CX93010) over a serial port.
package modem

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
)

// Modem sends AT commands and reports what the modem says on its own.
type Modem interface {
	// SendAT sends one command and returns the response lines, up to and
	// including the final result code, joined by "\n".
	SendAT(cmd []byte) (string, error)
	// Events is closed when the connection ends, by Close or by a port failure.
	Events() <-chan Event
	Close() error
}

type EventType string

const (
	EventRinging      EventType = "RING"
	EventCallerID     EventType = "CALLER_ID"
	EventCallProgress EventType = "CALL_PROGRESS"
	EventUnsolicited  EventType = "UNSOLICITED"
)

type Event struct {
	Type EventType
	Line string
}

var (
	ErrClosed  = errors.New("modem connection is closed")
	ErrTimeout = errors.New("modem response timeout")
)

const (
	commandTimeout = 5 * time.Second
	// Dialing and answering only finish after the line negotiates.
	callTimeout = 60 * time.Second
	// How often a blocked read returns, so that Close is noticed.
	readTimeout = 200 * time.Millisecond
)

type connection struct {
	port   io.ReadWriteCloser
	events chan Event
	done   chan struct{} // closed when readLoop exits
	stop   chan struct{} // closed by Close

	closeOnce sync.Once
	closeErr  error

	cmdMu sync.Mutex // one command at a time

	mu       sync.Mutex // guards the fields below
	command  string
	lines    []string
	response chan string // non-nil while a command is waiting
}

// Open opens the serial port and starts reading from it. Events are dropped
// when more than eventsBuffer of them are waiting to be consumed.
func Open(portName string, mode *serial.Mode, eventsBuffer int) (Modem, error) {
	port, err := serial.Open(portName, mode)
	if err != nil {
		return nil, fmt.Errorf("open modem %s: %w", portName, err)
	}
	if err := port.SetReadTimeout(readTimeout); err != nil {
		port.Close()
		return nil, fmt.Errorf("configure modem %s: %w", portName, err)
	}
	return newConnection(port, eventsBuffer), nil
}

func newConnection(port io.ReadWriteCloser, eventsBuffer int) *connection {
	c := &connection{
		port:   port,
		events: make(chan Event, eventsBuffer),
		done:   make(chan struct{}),
		stop:   make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *connection) Events() <-chan Event {
	return c.events
}

func (c *connection) Close() error {
	c.closeOnce.Do(func() {
		close(c.stop)
		c.closeErr = c.port.Close()
	})
	<-c.done
	return c.closeErr
}

func (c *connection) SendAT(cmd []byte) (string, error) {
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()

	select {
	case <-c.stop:
		return "", ErrClosed
	case <-c.done:
		return "", ErrClosed
	default:
	}

	command := string(cmd)
	response := make(chan string, 1)
	c.mu.Lock()
	c.command, c.lines, c.response = command, nil, response
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.response = nil
		c.mu.Unlock()
	}()

	// Only "\r": any extra character, such as "\n", can abort ATD and ATA.
	if _, err := c.port.Write([]byte(command + "\r")); err != nil {
		return "", fmt.Errorf("write %q: %w", command, err)
	}

	timeout := commandTimeout
	if upper := strings.ToUpper(command); strings.HasPrefix(upper, "ATD") || upper == "ATA" {
		timeout = callTimeout
	}

	select {
	case r := <-response:
		return r, nil
	case <-c.done:
		return "", ErrClosed
	case <-time.After(timeout):
		return "", ErrTimeout
	}
}

// readLoop splits the serial stream into lines until the port fails or closes.
func (c *connection) readLoop() {
	defer close(c.events)
	defer close(c.done)

	buf := make([]byte, 256)
	var line []byte
	for {
		n, err := c.port.Read(buf) // n == 0 with a nil error is a read timeout
		for _, b := range buf[:n] {
			if b != '\r' && b != '\n' {
				line = append(line, b)
				continue
			}
			if text := strings.TrimSpace(string(line)); text != "" {
				c.handleLine(text)
			}
			line = line[:0]
		}
		if err != nil {
			return
		}
		select {
		case <-c.stop:
			return
		default:
		}
	}
}

// handleLine routes a line to the waiting command, to the events, or to both.
func (c *connection) handleLine(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	eventType := classifyEvent(line)
	waiting := c.response != nil

	// Call progress is both news about the line and the result of ATD/ATA.
	if eventType != EventUnsolicited || !waiting {
		c.publish(Event{Type: eventType, Line: line})
	}
	if !waiting || eventType == EventRinging || eventType == EventCallerID || line == c.command {
		return // line == c.command is the modem echo
	}

	c.lines = append(c.lines, line)
	if eventType == EventCallProgress || line == "OK" || line == "VCON" || strings.HasPrefix(line, "ERROR") {
		c.response <- strings.Join(c.lines, "\n")
		c.response = nil
	}
}

func classifyEvent(line string) EventType {
	// The CX93010 sends caller ID as "NMBR = 123"; others omit the spaces.
	if key, _, found := strings.Cut(line, "="); found {
		switch strings.TrimSpace(key) {
		case "DATE", "TIME", "NMBR", "NAME":
			return EventCallerID
		}
	}

	switch word, _, _ := strings.Cut(line, " "); {
	case word == "RING":
		return EventRinging
	case word == "CONNECT", line == "NO CARRIER", line == "BUSY",
		line == "NO ANSWER", line == "NO DIALTONE":
		return EventCallProgress
	default:
		return EventUnsolicited
	}
}

func (c *connection) publish(event Event) {
	select {
	case c.events <- event:
	default: // never stall the read loop on a slow consumer
	}
}
