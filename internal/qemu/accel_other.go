//go:build !windows

package qemu

func windowsHypervisorPlatformEnabled() bool {
	return false
}

func windowsVirtIssue() string { return VirtOK }

func whpxQEMU64CPU() string { return "qemu64" }
