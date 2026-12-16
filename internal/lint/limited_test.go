package lint

import (
	"sync/atomic"
	"testing"
)

func TestLimitedRunsAtMostN(t *testing.T) {
	wg := newLimited(3)
	var running, most atomic.Int32
	for range 50 {
		wg.Add()
		go func() {
			defer wg.Done()
			n := running.Add(1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			running.Add(-1)
		}()
	}
	wg.Wait()
	if most.Load() > 3 {
		t.Fatalf("%d ran at once, want at most 3", most.Load())
	}
}
