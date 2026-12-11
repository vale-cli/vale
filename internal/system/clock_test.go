package system

import "testing"

// A span too short for a coarse clock must still read as time passing.
func TestClockResolvesShortSpans(t *testing.T) {
	for try := 0; try < 100; try++ {
		start, n := Clock(), 0
		for i := 0; i < 20000; i++ {
			n += i
		}
		if d := Clock() - start; d < 0 {
			t.Fatalf("clock went backwards: %v (%d)", d, n)
		} else if d > 0 {
			return
		}
	}
	t.Error("the clock never advanced across a short span")
}
