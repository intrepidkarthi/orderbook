package main

import (
	"math/bits"
	"syscall"
	"unsafe"
)

// Go's clock on Windows reads the interrupt time, which moves once per timer tick, half
// a millisecond at best. An engine command is a few hundred nanoseconds, so timed with
// it nearly every one would read zero. The performance counter usually moves every 100.
var (
	kernel32  = syscall.NewLazyDLL("kernel32.dll")
	procCount = kernel32.NewProc("QueryPerformanceCounter")
	procFreq  = kernel32.NewProc("QueryPerformanceFrequency")

	counterFreq = func() uint64 {
		var f int64
		if ok, _, err := procFreq.Call(uintptr(unsafe.Pointer(&f))); ok == 0 || f <= 0 {
			panic("QueryPerformanceFrequency: " + err.Error())
		}
		return uint64(f)
	}()
	// counter is a package variable so that reading the clock does not allocate. Only
	// one goroutine reads it.
	counter      int64
	counterStart = readCounter()
)

func readCounter() int64 {
	syscall.SyscallN(procCount.Addr(), uintptr(unsafe.Pointer(&counter)))
	return counter
}

// now is a monotonic clock in nanoseconds.
func now() int64 {
	hi, lo := bits.Mul64(uint64(readCounter()-counterStart), 1e9)
	ns, _ := bits.Div64(hi, lo, counterFreq)
	return int64(ns)
}
