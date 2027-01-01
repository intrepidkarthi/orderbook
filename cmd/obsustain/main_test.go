package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

// TestHistogramReadsWithinItsResolution: every bucket holds the values it claims to, and
// a quantile is at most one thirty-second low.
func TestHistogramReadsWithinItsResolution(t *testing.T) {
	for _, v := range []uint64{0, 1, 31, 32, 33, 63, 64, 65, 1000, 4095, 4096, 123_456_789, math.MaxInt64} {
		floor := bucketFloor(bucketOf(v))
		if floor > v || v-floor > v/32 {
			t.Errorf("%d reads back as %d", v, floor)
		}
	}
	var h histogram
	for i := 1; i <= 1000; i++ {
		h.add(time.Duration(i))
	}
	if got := h.quantile(.5); got < 480 || got > 501 {
		t.Errorf("the median of 1..1000 reads %d", got)
	}
	if h.max != 1000 {
		t.Errorf("max %d, want 1000", h.max)
	}
}

// TestRunHoldsTheBookAndMixesTheFlow: the book stays at its size, and trades and
// refused fill-or-kills both happen.
func TestRunHoldsTheBookAndMixesTheFlow(t *testing.T) {
	s, err := newStream(config{resting: 2000, seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	var sum summary
	for range 50_000 {
		if _, err := s.step(&sum); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.e.Book().Count(); n < 1900 || n > 2001 {
		t.Errorf("the book holds %d orders, want about 2000", n)
	}
	if sum.trades == 0 || sum.refused == 0 {
		t.Errorf("%d trades and %d refused fill-or-kills, want some of each", sum.trades, sum.refused)
	}
	var out strings.Builder
	if err := run(config{duration: 30 * time.Millisecond, interval: 10 * time.Millisecond, resting: 200}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "\n") < 3 || !strings.Contains(got, "total") {
		t.Errorf("unexpected report:\n%s", got)
	}
}

// TestClockResolvesACommand: a command takes a few hundred nanoseconds, so a clock that
// moves in larger steps than that would report most of them as zero.
func TestClockResolvesACommand(t *testing.T) {
	if cost, step := clockCost(); step <= 0 || step > 1000 || cost > 2000 {
		t.Errorf("a clock read costs %d ns and steps by %d ns", cost, step)
	}
	start := now()
	time.Sleep(50 * time.Millisecond)
	if d := time.Duration(now() - start); d < 45*time.Millisecond || d > 5*time.Second {
		t.Errorf("50 ms read as %v", d)
	}
}
