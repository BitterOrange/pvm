//go:build windows

package cli

import (
	"os"
	"testing"
	"unsafe"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestPickBestWindowsClientHWND(t *testing.T) {
	wins := []winCandidate{
		{HWND: 0x100, Title: "tvb-transfer - Thunar [dev1]", Class: "gdkWindowToplevel"},
		{HWND: 0x200, Title: "Task chat - Claude [dev1]", Class: "gdkWindowToplevel"},
		{HWND: 0x300, Title: "Other app [dev2]", Class: "gdkWindowToplevel"},
	}

	if got := pickBestWindowsClientHWND(wins, "dev1", "Task chat - Claude", "Claude"); got != 0x200 {
		t.Fatalf("exact match = %#x, want 0x200", got)
	}
	if got := pickBestWindowsClientHWND(wins, "dev1", "tvb-transfer", ""); got != 0x100 {
		t.Fatalf("substring match = %#x, want 0x100", got)
	}
	if got := pickBestWindowsClientHWND(wins, "dev1", "", "Claude"); got != 0x200 {
		t.Fatalf("app match = %#x, want 0x200", got)
	}
	if got := pickBestWindowsClientHWND(wins, "dev1", "", ""); got != 0x100 {
		t.Fatalf("vm suffix fallback = %#x, want 0x100", got)
	}
}

func TestNotifyIPCAuthAndActivate(t *testing.T) {
	p := paths.New(t.TempDir())
	bridge := newNotifyBridge("dev1", os.Getpid(), false)
	n := newHostNotifier(p, bridge)
	if n.ipcLn == nil || n.ipcPath == "" || n.token == "" {
		t.Fatal("expected IPC listener to start")
	}
	defer n.Close()

	// Wrong token must not handle activation.
	badResp, ok := callNotifyIPC(notifyIPCInfo{Addr: n.ipcLn.Addr().String(), Token: "wrong"}, 9, "Claude")
	if ok && badResp.Handled {
		t.Fatal("expected wrong token to be rejected")
	}

	// Valid token invokes bridge.activate and returns metadata.
	resp, ok := callNotifyIPC(notifyIPCInfo{Addr: n.ipcLn.Addr().String(), Token: n.token}, 10, "Claude")
	if !ok || !resp.Handled || resp.VM != "dev1" || resp.App != "Claude" {
		t.Fatalf("valid IPC resp = (%+v, %v)", resp, ok)
	}

	// Closing notifier removes its IPC file.
	ipcPath := n.ipcPath
	n.Close()
	if _, err := os.Stat(ipcPath); !os.IsNotExist(err) {
		t.Fatalf("expected IPC file %s to be removed on Close", ipcPath)
	}
}

func TestWindowsCOMActivatorVtable(t *testing.T) {
	if globalToastFactoryObj.vtbl == nil || globalToastActivatorObj.vtbl == nil {
		t.Fatal("expected initialized COM vtables")
	}
	var ppv uintptr
	hr := toastFactoryCreateInstance(
		uintptr(unsafe.Pointer(&globalToastFactoryObj)),
		0,
		&iidINotificationActivationCallback,
		&ppv,
	)
	if hr != 0 || ppv != uintptr(unsafe.Pointer(&globalToastActivatorObj)) {
		t.Fatalf("CreateInstance = (hr=%#x, ppv=%#x)", hr, ppv)
	}

	// Unsupported IID must return E_NOINTERFACE and clear ppv.
	if hr := toastActivatorQI(
		uintptr(unsafe.Pointer(&globalToastActivatorObj)),
		&iidIClassFactory,
		&ppv,
	); hr != eNoInterface || ppv != 0 {
		t.Fatalf("unexpected QI result for wrong IID: hr=%#x ppv=%#x", hr, ppv)
	}
}
