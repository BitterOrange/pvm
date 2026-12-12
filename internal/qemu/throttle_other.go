//go:build !windows

package qemu

// keepFullSpeed has nothing to do: only Windows throttles QEMU by itself.
func keepFullSpeed(int) {}
