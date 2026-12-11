//go:build !windows

package system

import "time"

var clockStart = time.Now()

// Clock is a monotonic reading for timing short spans: subtract two.
func Clock() time.Duration {
	return time.Since(clockStart)
}
