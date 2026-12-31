//go:build windows

package qemu

import "testing"

func TestWHPXQEMU64Model(t *testing.T) {
	for bits, want := range map[uint64]string{
		0:    "qemu64",
		0x60: "qemu64",
		0x0c: "qemu64,+ssse3,+sse4.1",
		0x9c: "qemu64,+ssse3,+sse4.1,+sse4.2,+popcnt",
	} {
		if got := whpxQEMU64Model(bits); got != want {
			t.Errorf("bits %#x: got %q, want %q", bits, got, want)
		}
	}
}

func TestClassifyWindowsVirt(t *testing.T) {
	cases := []struct {
		name    string
		dll     bool
		present bool
		cpuid   bool
		pfVirt  bool
		want    string
	}{
		{"ok with cpuid bit", true, true, true, false, VirtOK},
		{"ok with firmware bit", true, true, false, true, VirtOK},
		{"ok overrides missing dll", false, true, false, false, VirtOK},
		{"bios and whpx disabled", false, false, false, false, VirtBIOSAndWHPX},
		{"bios disabled only", true, false, false, false, VirtBIOSDisabled},
		{"whpx disabled with cpuid", false, false, true, false, VirtWHPXDisabled},
		{"whpx disabled with firmware", false, false, false, true, VirtWHPXDisabled},
		{"whpx not running with cpuid", true, false, true, false, VirtWHPXNotRunning},
		{"whpx not running with firmware", true, false, false, true, VirtWHPXNotRunning},
	}
	for _, tc := range cases {
		if got := ClassifyWindowsVirt(tc.dll, tc.present, tc.cpuid, tc.pfVirt); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWindowsVirtIssueLive(t *testing.T) {
	got := windowsVirtIssue()
	switch got {
	case VirtOK, VirtBIOSAndWHPX, VirtBIOSDisabled, VirtWHPXDisabled, VirtWHPXNotRunning:
	default:
		t.Fatalf("unexpected windowsVirtIssue result: %q", got)
	}
}
