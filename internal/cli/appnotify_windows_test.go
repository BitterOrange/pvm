//go:build windows

package cli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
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

func TestToastActivatorCommand(t *testing.T) {
	dir := `C:\Program Files\PVM`
	cliExe := filepath.Join(dir, "pvm.exe")
	desktopExe := filepath.Join(dir, "pvm-desktop.exe")

	t.Run("prefers sibling pvm-desktop.exe when present", func(t *testing.T) {
		var checked string
		got := toastActivatorCommand(cliExe, func(path string) bool {
			checked = path
			return path == desktopExe
		})
		if checked != desktopExe {
			t.Fatalf("checked %q, want %q", checked, desktopExe)
		}
		want := `"` + desktopExe + `" --toast-activate`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("falls back to self when pvm-desktop.exe is missing", func(t *testing.T) {
		got := toastActivatorCommand(cliExe, func(string) bool { return false })
		want := `"` + cliExe + `" app __toast-activate`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("falls back to self when exists func is nil", func(t *testing.T) {
		got := toastActivatorCommand(cliExe, nil)
		want := `"` + cliExe + `" app __toast-activate`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("uses pvm-desktop.exe when already invoked from desktop binary", func(t *testing.T) {
		got := toastActivatorCommand(desktopExe, func(path string) bool {
			return path == desktopExe
		})
		want := `"` + desktopExe + `" --toast-activate`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestToastActivationOpenUpdatesDispatchesBeforeVMValidation(t *testing.T) {
	payload := toastLaunchPayload{
		Action: "open-updates",
		Tag:    "v2.5.0",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)

	var decoded toastLaunchPayload
	b, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Action != "open-updates" || decoded.Tag != "v2.5.0" || decoded.VM != "" {
		t.Fatalf("unexpected round-trip payload: %+v", decoded)
	}

	prev := toastOpenUpdatesFn
	var gotTag string
	called := false
	toastOpenUpdatesFn = func(tag string) {
		called = true
		gotTag = tag
	}
	t.Cleanup(func() { toastOpenUpdatesFn = prev })

	handleToastActivation(nil, encoded)
	if !called || gotTag != "v2.5.0" {
		t.Fatalf("expected open-updates dispatch with v2.5.0, got called=%v tag=%q", called, gotTag)
	}
}
