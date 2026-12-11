package system

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	procQPC       = kernel32.NewProc("QueryPerformanceCounter")
	procQPCFreq   = kernel32.NewProc("QueryPerformanceFrequency")
	clockFreq     = qpc(procQPCFreq)
	clockFallback = time.Now()
)

func qpc(p *windows.LazyProc) int64 {
	var v int64
	if p.Find() != nil {
		return 0
	}
	if r, _, _ := p.Call(uintptr(unsafe.Pointer(&v))); r == 0 {
		return 0
	}
	return v
}

// Clock is a monotonic reading for timing short spans: subtract two. The
// runtime's clock ticks about once a millisecond here, which reads most rules
// as taking no time at all, so this asks the performance counter.
func Clock() time.Duration {
	if clockFreq <= 0 {
		return time.Since(clockFallback)
	}
	n := qpc(procQPC)
	sec, rem := n/clockFreq, n%clockFreq
	return time.Duration(sec)*time.Second + time.Duration(rem*int64(time.Second)/clockFreq)
}
