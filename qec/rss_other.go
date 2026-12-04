//go:build !windows && !linux

package qec

func processRSS() *uint64 { return nil }
