//go:build !windows

package main

import "time"

var clockStart = time.Now()

// now is a monotonic clock in nanoseconds.
func now() int64 { return int64(time.Since(clockStart)) }
