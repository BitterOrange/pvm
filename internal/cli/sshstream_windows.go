//go:build windows

package cli

import "golang.org/x/sys/windows"

func raiseSSHStreamPriority() {
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS)
}
