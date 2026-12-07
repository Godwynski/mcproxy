package xray

import (
	"syscall"
	"time"
	"unsafe"
)

func init() {
	// The runtime's Windows monotonic clock is updated at interrupt intervals.
	// QPC resolves cache mutex holds that are shorter than one interval.
	kernel := syscall.NewLazyDLL("kernel32.dll")
	qpc := kernel.NewProc("QueryPerformanceCounter")
	qpf := kernel.NewProc("QueryPerformanceFrequency")
	var frequency int64
	if ok, _, _ := qpf.Call(uintptr(unsafe.Pointer(&frequency))); ok == 0 || frequency <= 0 {
		return
	}
	newSubChunkBenchmarkClock = func() func() time.Duration {
		var epoch int64
		qpc.Call(uintptr(unsafe.Pointer(&epoch)))
		return func() time.Duration {
			var counter int64
			qpc.Call(uintptr(unsafe.Pointer(&counter)))
			return time.Duration((counter - epoch) * int64(time.Second) / frequency)
		}
	}
}
