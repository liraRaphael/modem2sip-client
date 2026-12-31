package modem

import (
	"errors"
	"io"
	"testing"
)

func TestClassifyEvent(t *testing.T) {
	tests := map[string]EventType{
		"RING":               EventRinging,
		"RING 1":             EventRinging,
		"NMBR=15551234567":   EventCallerID,
		"NMBR = 15551234567": EventCallerID,
		"DATE = 1231":        EventCallerID,
		"CONNECT 9600":       EventCallProgress,
		"NO CARRIER":         EventCallProgress,
		"NO DIALTONE":        EventCallProgress,
		"OK":                 EventUnsolicited,
	}

	for line, want := range tests {
		if got := classifyEvent(line); got != want {
			t.Errorf("classifyEvent(%q) = %q, expected %q", line, got, want)
		}
	}
}

// fakePort answers every write with a fixed reply.
type fakePort struct {
	*io.PipeReader
	input *io.PipeWriter
	reply string
}

func (p *fakePort) Write(b []byte) (int, error) {
	go p.input.Write([]byte(p.reply))
	return len(b), nil
}

func newFake(reply string) *connection {
	r, w := io.Pipe()
	return newConnection(&fakePort{PipeReader: r, input: w, reply: reply}, 8)
}

func TestSendAT(t *testing.T) {
	tests := []struct{ command, reply, want string }{
		{"ATI", "ATI\r\r\n56000\r\n\r\nOK\r\n", "56000\nOK"},
		{"ATD123", "\r\nBUSY\r\n", "BUSY"},
		{"ATZ", "\r\nRING\r\n\r\nOK\r\n", "OK"},
	}

	for _, test := range tests {
		c := newFake(test.reply)
		got, err := c.SendAT([]byte(test.command))
		if err != nil || got != test.want {
			t.Errorf("SendAT(%q) = (%q, %v), expected %q", test.command, got, err, test.want)
		}
		c.Close()
	}
}

func TestClose(t *testing.T) {
	c := newFake("")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, open := <-c.Events(); open {
		t.Error("expected events channel to be closed")
	}
	if _, err := c.SendAT([]byte("AT")); !errors.Is(err, ErrClosed) {
		t.Errorf("SendAT after Close = %v, expected ErrClosed", err)
	}
}
