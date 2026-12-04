//go:build linux

package qec

import (
	"os"
	"strconv"
	"strings"
)

func processRSS() *uint64 {
	raw, e := os.ReadFile("/proc/self/statm")
	if e != nil {
		return nil
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return nil
	}
	pages, e := strconv.ParseUint(fields[1], 10, 64)
	if e != nil || pages > ^uint64(0)/uint64(os.Getpagesize()) {
		return nil
	}
	n := pages * uint64(os.Getpagesize())
	return &n
}
