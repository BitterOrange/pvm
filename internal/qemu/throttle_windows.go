//go:build windows

package qemu

import (
	"log"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation")

// processPowerThrottling is ProcessPowerThrottling of
// PROCESS_INFORMATION_CLASS.
const processPowerThrottling = 4

// keepFullSpeed takes QEMU out of Windows' power throttling (EcoQoS),
// which Windows otherwise decides for itself and applied to QEMU, a
// process without a window. Measured in a WHPX VM: Xpra's jpeg encoder
// took 29 ms a frame instead of 20, and Chrome drew 20 frames a second
// instead of 26 while scrolling. A failure only costs that speed, so it is
// logged.
func keepFullSpeed(pid int) {
	h, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION, false, uint32(pid))
	if err != nil {
		log.Printf("qemu: pid %d stays under power throttling: %v", pid, err)
		return
	}
	defer windows.CloseHandle(h)
	// PROCESS_POWER_THROTTLING_STATE: version 1, execution speed
	// controlled and off
	state := struct{ Version, ControlMask, StateMask uint32 }{1, 1, 0}
	if r, _, err := procSetProcessInformation.Call(uintptr(h), processPowerThrottling, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state)); r == 0 {
		log.Printf("qemu: pid %d stays under power throttling: %v", pid, err)
	}
}
