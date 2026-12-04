//go:build windows

package qec

import (
	"syscall"
	"unsafe"
)

var getQECMemoryInfo = syscall.NewLazyDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func processRSS() *uint64 {
	type counters struct {
		Size, Faults                                                                       uint32
		Peak, WorkingSet, PeakPaged, Paged, PeakNonpaged, Nonpaged, Pagefile, PeakPagefile uintptr
	}
	c := counters{}
	c.Size = uint32(unsafe.Sizeof(c))
	process, e := syscall.GetCurrentProcess()
	if e != nil {
		return nil
	}
	ok, _, _ := getQECMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&c)), uintptr(c.Size))
	if ok == 0 {
		return nil
	}
	n := uint64(c.WorkingSet)
	return &n
}
