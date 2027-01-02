/*
File: busy_test.go
Description: Tests of the confirmation of busy reports from the line.
Authors: liraRaphael and Claude (AI)
*/

package bridge

import (
	"testing"
	"time"
)

// TestBusyCounterWindow verifies that reports are counted only inside the window.
func TestBusyCounterWindow(t *testing.T) {
	var c busyCounter
	start := time.Date(2027, 1, 2, 11, 0, 0, 0, time.UTC)
	window := 3 * time.Second

	if got := c.hit(start, window); got != 1 {
		t.Fatalf("first report: count = %d, want 1", got)
	}
	if got := c.hit(start.Add(2*time.Second), window); got != 2 {
		t.Fatalf("second report inside the window: count = %d, want 2", got)
	}
	// The first two are now older than the window, so only this one counts.
	if got := c.hit(start.Add(10*time.Second), window); got != 1 {
		t.Fatalf("report after the window: count = %d, want 1", got)
	}
}

// TestBusyCounterConfirms verifies that a lone report does not reach the
// confirmation count, and that two reports in the window do.
func TestBusyCounterConfirms(t *testing.T) {
	var c busyCounter
	now := time.Date(2027, 1, 2, 11, 0, 0, 0, time.UTC)
	const need = 2
	window := 3 * time.Second

	if c.hit(now, window) >= need {
		t.Fatal("a single report was confirmed")
	}
	if c.hit(now.Add(time.Second), window) < need {
		t.Fatal("two reports inside the window were not confirmed")
	}
}
