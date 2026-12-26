//go:build linux && cgo

package main

func (b *LinuxBackend) NeedsAsyncFallback() bool {
	return true
}
