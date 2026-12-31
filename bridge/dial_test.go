/*
File: dial_test.go
Description: Tests of collecting the keys of the IVR and of the line dial, and of the number checks.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

// keysOf returns a channel with the keys already queued.
func keysOf(keys string) chan byte {
	ch := make(chan byte, len(keys))
	for i := range len(keys) {
		ch <- keys[i]
	}
	return ch
}

func TestReadDigitsStopsAtTerminator(t *testing.T) {
	digits, err := readDigits(context.Background(), keysOf("123#45"), nil, time.Second, 11, '#')
	if err != nil || digits != "123" {
		t.Fatalf("digits %q, error %v; want \"123\"", digits, err)
	}
}

func TestReadDigitsStopsAtCount(t *testing.T) {
	digits, err := readDigits(context.Background(), keysOf("1234"), nil, time.Second, 4, 0)
	if err != nil || digits != "1234" {
		t.Fatalf("digits %q, error %v; want \"1234\"", digits, err)
	}
}

func TestReadDigitsZeroTerminatorIsNotMatched(t *testing.T) {
	digits, err := readDigits(context.Background(), keysOf("1\x00"), nil, time.Second, 2, 0)
	if err != nil || digits != "1\x00" {
		t.Fatalf("digits %q, error %v; a zero terminator must not end the digits", digits, err)
	}
}

func TestReadDigitsTimeout(t *testing.T) {
	_, err := readDigits(context.Background(), keysOf("12"), nil, 30*time.Millisecond, 5, '#')
	if !errors.Is(err, errKeyTimeout) {
		t.Fatalf("error %v, want a key timeout", err)
	}
}

func TestReadDigitsHangUp(t *testing.T) {
	ended := make(chan struct{})
	close(ended)
	_, err := readDigits(context.Background(), make(chan byte), ended, time.Second, 5, '#')
	if !errors.Is(err, errHungUp) {
		t.Fatalf("error %v, want the other side hung up", err)
	}
}

func TestReadDigitsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readDigits(ctx, make(chan byte), nil, time.Second, 5, '#'); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want canceled", err)
	}
}

func TestInRange(t *testing.T) {
	tests := []struct {
		digits   string
		low, max int
		want     bool
	}{
		{"0", 0, 300, true},
		{"300", 0, 300, true},
		{"301", 0, 300, false},
		{"0300", 0, 300, true},
		{"", 0, 300, false},
		{"12a", 0, 300, false},
		{"1234567890123456789012", 0, 1 << 30, false}, // too long
		{"11999998888", 1, 99999999999, true},
		{"5", 10, 20, false},
	}
	for _, test := range tests {
		if got := inRange(test.digits, test.low, test.max); got != test.want {
			t.Errorf("inRange(%q, %d, %d) = %v, want %v", test.digits, test.low, test.max, got, test.want)
		}
	}
}

func TestValidLineDial(t *testing.T) {
	s := &session{Bridge: &Bridge{config: Config{LineDialPrefix: "1", LineDialDigits: 4}}}
	tests := map[string]bool{
		"1001":  true,
		"1234":  true,
		"2001":  false, // prefix
		"100":   false, // too short
		"10011": false,
		"10a1":  false,
	}
	for digits, want := range tests {
		if got := s.validLineDial(digits); got != want {
			t.Errorf("validLineDial(%q) = %v, want %v", digits, got, want)
		}
	}
}
