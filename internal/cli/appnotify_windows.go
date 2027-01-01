//go:build windows

package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const (
	notifyAppID            = "pvm.Desktop"
	notifyAUMIDKey         = `Software\Classes\AppUserModelId\pvm.Desktop`
	notifyActivatorCLSID   = "{7B41F92E-6D3A-4E81-9C52-8A1F4B2D7E90}"
	notifyActivatorKeyPath = `Software\Classes\CLSID\` + notifyActivatorCLSID + `\LocalServer32`

	clsctxLocalServer = 0x4
	regclsMultipleUse = 1
	swRestore         = 9
	wsExToolWindow    = 0x00000080
	gwlExStyle        = ^uintptr(19) // -20
	eNoInterface      = 0x80004002
	ePointer          = 0x80004003
	classENoAggr      = 0x80040110
	coinitMultiThread = 0x0
	asfwAny           = ^uintptr(0) // -1
)

var (
	modOle32  = windows.NewLazySystemDLL("ole32.dll")
	modUser32 = windows.NewLazySystemDLL("user32.dll")
	modK32    = windows.NewLazySystemDLL("kernel32.dll")

	procCoInitializeEx           = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize           = modOle32.NewProc("CoUninitialize")
	procCoRegisterClassObject    = modOle32.NewProc("CoRegisterClassObject")
	procCoRevokeClassObject      = modOle32.NewProc("CoRevokeClassObject")
	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW            = modUser32.NewProc("GetClassNameW")
	procGetWindowTextLengthW     = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procGetWindowLongPtrW        = modUser32.NewProc("GetWindowLongPtrW")
	procIsWindowVisible          = modUser32.NewProc("IsWindowVisible")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procBringWindowToTop         = modUser32.NewProc("BringWindowToTop")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procSetActiveWindow          = modUser32.NewProc("SetActiveWindow")
	procAttachThreadInput        = modUser32.NewProc("AttachThreadInput")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")
	procGetCurrentThreadId       = modK32.NewProc("GetCurrentThreadId")

	iidIUnknown = windows.GUID{
		Data1: 0x00000000,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIClassFactory = windows.GUID{
		Data1: 0x00000001,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidINotificationActivationCallback = windows.GUID{
		Data1: 0x53E31837,
		Data2: 0x6600,
		Data3: 0x4A81,
		Data4: [8]byte{0x93, 0x95, 0x75, 0xCF, 0xFE, 0x74, 0x6F, 0x94},
	}
	clsidPVMToastActivator = windows.GUID{
		Data1: 0x7B41F92E,
		Data2: 0x6D3A,
		Data3: 0x4E81,
		Data4: [8]byte{0x9C, 0x52, 0x8A, 0x1F, 0x4B, 0x2D, 0x7E, 0x90},
	}
)

type toastLaunchPayload struct {
	VM      string `json:"vm,omitempty"`
	Desktop bool   `json:"desktop,omitempty"`
	ID      uint32 `json:"id,omitempty"`
	App     string `json:"app,omitempty"`
	Action  string `json:"action,omitempty"`
	Tag     string `json:"tag,omitempty"`
}

var toastOpenUpdatesFn = launchDesktopOpenUpdates

func launchDesktopOpenUpdates(_ string) {
	self, err := os.Executable()
	if err != nil || self == "" {
		return
	}
	target := self
	if !strings.EqualFold(filepath.Base(self), "pvm-desktop.exe") {
		sibling := filepath.Join(filepath.Dir(self), "pvm-desktop.exe")
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			target = sibling
		} else {
			return
		}
	}
	cmd := exec.Command(target, "--open-updates")
	fsutil.ConfigureHiddenCmd(cmd)
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

const windowsOneShotToastScript = `
$ErrorActionPreference = 'Stop'
$line = [Console]::In.ReadLine()
if ([string]::IsNullOrWhiteSpace($line)) { exit 0 }
$raw = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))
$obj = $raw | ConvertFrom-Json
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('pvm.Desktop')
$t = [System.Security.SecurityElement]::Escape([string]$obj.title)
$b = [System.Security.SecurityElement]::Escape([string]$obj.body)
$l = [System.Security.SecurityElement]::Escape([string]$obj.launch)
$xmlStr = "<toast launch='$l'><visual><binding template='ToastGeneric'><text>$t</text><text>$b</text></binding></visual></toast>"
$doc = New-Object Windows.Data.Xml.Dom.XmlDocument
$doc.LoadXml($xmlStr)
$toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
$notifier.Show($toast)
`

// NotifyDesktopUpdateReady displays a best-effort Windows toast notification
// for a verified, downloaded PVM Desktop update. Clicking it launches PVM
// Desktop with --open-updates.
func NotifyDesktopUpdateReady(tag, title, body string) {
	ensureWindowsNotifyAUMID()
	launchJSON, err := json.Marshal(toastLaunchPayload{
		Action: "open-updates",
		Tag:    tag,
	})
	if err != nil {
		return
	}
	raw, err := json.Marshal(struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Launch string `json:"launch"`
	}{
		Title:  title,
		Body:   body,
		Launch: base64.RawURLEncoding.EncodeToString(launchJSON),
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsOneShotToastScript)
	fsutil.ConfigureHiddenCmd(cmd)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(raw) + "\n")
	_ = cmd.Run()
}

type notifyIPCInfo struct {
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	ClientPID int    `json:"client_pid"`
}

type notifyIPCReq struct {
	Token string `json:"token"`
	ID    uint32 `json:"id"`
	App   string `json:"app,omitempty"`
}

type notifyIPCResp struct {
	Handled   bool   `json:"handled"`
	ClientPID int    `json:"client_pid"`
	VM        string `json:"vm"`
	Title     string `json:"title,omitempty"`
	App       string `json:"app,omitempty"`
}

func clientProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func notifyIPCFile(p *paths.Paths, vmName string, desktop bool) string {
	name := "notify.ipc"
	if desktop {
		name = "notify-desktop.ipc"
	}
	return filepath.Join(p.VMDir(vmName), name)
}

func toastActivatorCommand(self string, exists func(string) bool) string {
	desktopExe := filepath.Join(filepath.Dir(self), "pvm-desktop.exe")
	if exists != nil && exists(desktopExe) {
		return fmt.Sprintf(`"%s" --toast-activate`, desktopExe)
	}
	return fmt.Sprintf(`"%s" app __toast-activate`, self)
}

func toastCLIPath() string {
	self, err := os.Executable()
	if err != nil || self == "" {
		return ""
	}
	if strings.EqualFold(filepath.Base(self), "pvm-desktop.exe") {
		sibling := filepath.Join(filepath.Dir(self), "pvm.exe")
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			return sibling
		}
		found, err := exec.LookPath("pvm.exe")
		if err != nil {
			return ""
		}
		return found
	}
	return self
}

func ensureWindowsNotifyAUMID() {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, notifyAUMIDKey, registry.SET_VALUE)
	if err == nil {
		_ = k.SetStringValue("DisplayName", "PVM")
		_ = k.SetStringValue("CustomActivator", notifyActivatorCLSID)
		_ = k.Close()
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		return
	}
	fileExists := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	}
	ck, _, err := registry.CreateKey(registry.CURRENT_USER, notifyActivatorKeyPath, registry.SET_VALUE)
	if err == nil {
		_ = ck.SetStringValue("", toastActivatorCommand(self, fileExists))
		_ = ck.Close()
	}
}

const windowsToastWorkerScript = `
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class PvmToastWin32 {
    [DllImport("user32.dll")]
    public static extern bool AllowSetForegroundWindow(int dwProcessId);
}
"@ -ErrorAction SilentlyContinue | Out-Null
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('pvm.Desktop')
$toasts = New-Object 'System.Collections.Generic.Dictionary[string,object]'
$order = New-Object 'System.Collections.Generic.Queue[string]'
while ($null -ne ($line = [Console]::In.ReadLine())) {
  if ([string]::IsNullOrWhiteSpace($line)) { continue }
  try {
    $raw = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))
    $obj = $raw | ConvertFrom-Json
    $t = [System.Security.SecurityElement]::Escape([string]$obj.title)
    $b = [System.Security.SecurityElement]::Escape([string]$obj.body)
    $l = [System.Security.SecurityElement]::Escape([string]$obj.launch)
    $xmlStr = "<toast launch='$l'><visual><binding template='ToastGeneric'><text>$t</text><text>$b</text></binding></visual></toast>"
    $doc = New-Object Windows.Data.Xml.Dom.XmlDocument
    $doc.LoadXml($xmlStr)
    $toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
    $id = [string]$obj.id
    $appB64 = [string]$obj.app_b64
    $handler = [Windows.Foundation.TypedEventHandler[Windows.UI.Notifications.ToastNotification, System.Object]]{
      param($sender, $e)
      try { [PvmToastWin32]::AllowSetForegroundWindow(-1) | Out-Null } catch {}
      [Console]::Out.WriteLine("ACTIVATE $id $appB64")
      [Console]::Out.Flush()
    }.GetNewClosure()
    try { $null = $toast.add_Activated($handler) } catch {}
    $key = "$id-$([Guid]::NewGuid().ToString('N'))"
    $toasts[$key] = $toast
    $order.Enqueue($key)
    while ($order.Count -gt 64) {
      $old = $order.Dequeue()
      [void]$toasts.Remove($old)
    }
    $notifier.Show($toast)
  } catch {
  }
}
`

type hostNotifier struct {
	paths   *paths.Paths
	bridge  *notifyBridge
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	ipcLn   net.Listener
	ipcPath string
	ipcRaw  []byte
	token   string
}

func newHostNotifier(p *paths.Paths, bridge *notifyBridge) *hostNotifier {
	n := &hostNotifier{paths: p, bridge: bridge}
	n.startIPC()
	return n
}

func (n *hostNotifier) startIPC() {
	if n.paths == nil || n.bridge == nil {
		return
	}
	var tok [16]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	token := hex.EncodeToString(tok[:])
	info := notifyIPCInfo{
		Addr:      ln.Addr().String(),
		Token:     token,
		ClientPID: n.bridge.clientPID,
	}
	raw, err := json.Marshal(info)
	if err != nil {
		_ = ln.Close()
		return
	}
	ipcPath := notifyIPCFile(n.paths, n.bridge.vmName, n.bridge.desktop)
	if err := os.MkdirAll(filepath.Dir(ipcPath), 0o700); err != nil {
		_ = ln.Close()
		return
	}
	if err := fsutil.AtomicWrite(ipcPath, raw, 0o600); err != nil {
		_ = ln.Close()
		return
	}
	n.ipcLn = ln
	n.ipcPath = ipcPath
	n.ipcRaw = raw
	n.token = token
	go n.serveIPC(ln)
}

func (n *hostNotifier) serveIPC(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go n.handleIPCConn(conn)
	}
}

func (n *hostNotifier) handleIPCConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	var req notifyIPCReq
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&req); err != nil {
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(n.token)) != 1 {
		return
	}
	ev, ok := n.bridge.activate(req.ID, req.App)
	resp := notifyIPCResp{
		Handled:   ok,
		ClientPID: n.bridge.clientPID,
		VM:        n.bridge.vmName,
		Title:     ev.Title,
		App:       firstNonEmpty(ev.App, req.App),
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

func (n *hostNotifier) ensureWorker() error {
	if n.stdin != nil {
		return nil
	}
	ensureWindowsNotifyAUMID()
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsToastWorkerScript)
	fsutil.ConfigureHiddenCmd(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return err
	}
	n.cmd = cmd
	n.stdin = in
	n.stdout = out
	go n.readWorkerEvents(out)
	return nil
}

func (n *hostNotifier) readWorkerEvents(r io.ReadCloser) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "ACTIVATE ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		id64, err := strconv.ParseUint(fields[1], 10, 32)
		if err != nil || id64 == 0 {
			continue
		}
		appName := ""
		if len(fields) >= 3 {
			if raw, err := base64.StdEncoding.DecodeString(fields[2]); err == nil {
				appName = string(raw)
			}
		}
		if n.bridge != nil {
			go func(id uint32, app string) {
				if ev, ok := n.bridge.activate(id, app); ok {
					focusWindowsClientWindow(n.bridge.clientPID, n.bridge.vmName, ev.Title, firstNonEmpty(ev.App, app))
				}
			}(uint32(id64), appName)
		}
	}
}

func (n *hostNotifier) Show(item notifyItem) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.ensureWorker(); err != nil {
		return err
	}
	launchJSON, err := json.Marshal(toastLaunchPayload{
		VM:      n.bridge.vmName,
		Desktop: n.bridge.desktop,
		ID:      item.ID,
		App:     item.App,
	})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Launch string `json:"launch"`
		ID     uint32 `json:"id"`
		AppB64 string `json:"app_b64"`
	}{
		Title:  item.Title,
		Body:   item.Body,
		Launch: base64.RawURLEncoding.EncodeToString(launchJSON),
		ID:     item.ID,
		AppB64: base64.StdEncoding.EncodeToString([]byte(item.App)),
	})
	if err != nil {
		return err
	}
	line := base64.StdEncoding.EncodeToString(raw) + "\n"
	if _, err := io.WriteString(n.stdin, line); err != nil {
		n.resetLocked()
		return fmt.Errorf("write toast worker: %w", err)
	}
	return nil
}

func (n *hostNotifier) resetLocked() {
	if n.stdin != nil {
		_ = n.stdin.Close()
		n.stdin = nil
	}
	if n.stdout != nil {
		_ = n.stdout.Close()
		n.stdout = nil
	}
	if n.cmd != nil {
		_ = n.cmd.Process.Kill()
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}

func (n *hostNotifier) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ipcLn != nil {
		_ = n.ipcLn.Close()
		n.ipcLn = nil
	}
	if n.ipcPath != "" {
		if cur, err := os.ReadFile(n.ipcPath); err == nil && bytes.Equal(cur, n.ipcRaw) {
			_ = os.Remove(n.ipcPath)
		}
		n.ipcPath = ""
	}
	if n.stdin != nil {
		_ = n.stdin.Close()
		n.stdin = nil
	}
	if n.stdout != nil {
		_ = n.stdout.Close()
		n.stdout = nil
	}
	if n.cmd != nil {
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}

type winCandidate struct {
	HWND  uintptr
	Title string
	Class string
}

func pickBestWindowsClientHWND(wins []winCandidate, vmName, guestTitle, appName string) uintptr {
	wantExact := ""
	if guestTitle != "" {
		wantExact = strings.ToLower(guestTitle + " [" + vmName + "]")
	}
	wantGuest := strings.ToLower(guestTitle)
	wantApp := strings.ToLower(appName)
	suffix := strings.ToLower(" [" + vmName + "]")

	var bestHWND uintptr
	bestScore := 0
	for _, w := range wins {
		tl := strings.ToLower(w.Title)
		score := 20
		switch {
		case wantExact != "" && (tl == wantExact || tl == wantGuest):
			score = 100
		case wantGuest != "" && strings.Contains(tl, wantGuest):
			score = 80
		case wantApp != "" && strings.Contains(tl, wantApp):
			score = 60
		case w.Class == "gdkWindowToplevel" && strings.HasSuffix(tl, suffix):
			score = 40
		}
		if score > bestScore {
			bestScore = score
			bestHWND = w.HWND
		}
	}
	return bestHWND
}

func allowSetForegroundWindow(pid int) {
	if pid <= 0 {
		_, _, _ = procAllowSetForegroundWindow.Call(asfwAny)
		return
	}
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(uint32(pid)))
}

func focusWindowsClientWindow(clientPID int, vmName, guestTitle, appName string) {
	if clientPID <= 0 {
		return
	}
	var wins []winCandidate
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if int(pid) != clientPID {
			return 1
		}
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return 1
		}
		exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
		if exStyle&wsExToolWindow != 0 {
			return 1
		}
		var clsBuf [256]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&clsBuf[0])), uintptr(len(clsBuf)))
		cls := windows.UTF16ToString(clsBuf[:n])
		if cls == "gdkWindowTemp" {
			return 1
		}
		tlen, _, _ := procGetWindowTextLengthW.Call(hwnd)
		title := ""
		if tlen > 0 {
			buf := make([]uint16, tlen+1)
			m, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			title = windows.UTF16ToString(buf[:m])
		}
		wins = append(wins, winCandidate{HWND: hwnd, Title: title, Class: cls})
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)

	hwnd := pickBestWindowsClientHWND(wins, vmName, guestTitle, appName)
	if hwnd == 0 {
		return
	}
	if ico, _, _ := procIsIconic.Call(hwnd); ico != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	}
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	if fg, _, _ := procGetForegroundWindow.Call(); fg == hwnd {
		return
	}
	var fgTID, curTID uintptr
	if fg, _, _ := procGetForegroundWindow.Call(); fg != 0 {
		fgTID, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	curTID, _, _ = procGetCurrentThreadId.Call()
	if fgTID != 0 && fgTID != curTID {
		_, _, _ = procAttachThreadInput.Call(curTID, fgTID, 1)
		_, _, _ = procBringWindowToTop.Call(hwnd)
		_, _, _ = procSetForegroundWindow.Call(hwnd)
		_, _, _ = procSetActiveWindow.Call(hwnd)
		_, _, _ = procAttachThreadInput.Call(curTID, fgTID, 0)
	}
}

// Pure-Go COM server implementing IClassFactory + INotificationActivationCallback.
type iClassFactoryVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	CreateInstance uintptr
	LockServer     uintptr
}

type iNotificationActivationCallbackVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Activate       uintptr
}

type toastClassFactoryObj struct {
	vtbl *iClassFactoryVtbl
}

type toastActivatorObj struct {
	vtbl *iNotificationActivationCallbackVtbl
}

var (
	toastPaths    *paths.Paths
	toastDoneOnce sync.Once
	toastDoneCh   chan struct{}

	globalToastActivatorVtbl = iNotificationActivationCallbackVtbl{
		QueryInterface: syscall.NewCallback(toastActivatorQI),
		AddRef:         syscall.NewCallback(toastCOMAddRef),
		Release:        syscall.NewCallback(toastCOMRelease),
		Activate:       syscall.NewCallback(toastActivatorActivate),
	}
	globalToastActivatorObj = toastActivatorObj{
		vtbl: &globalToastActivatorVtbl,
	}

	globalToastFactoryVtbl = iClassFactoryVtbl{
		QueryInterface: syscall.NewCallback(toastFactoryQI),
		AddRef:         syscall.NewCallback(toastCOMAddRef),
		Release:        syscall.NewCallback(toastCOMRelease),
		CreateInstance: syscall.NewCallback(toastFactoryCreateInstance),
		LockServer:     syscall.NewCallback(toastFactoryLockServer),
	}
	globalToastFactoryObj = toastClassFactoryObj{
		vtbl: &globalToastFactoryVtbl,
	}
)

func toastCOMAddRef(_ uintptr) uintptr  { return 2 }
func toastCOMRelease(_ uintptr) uintptr { return 1 }

func toastFactoryQI(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	if riid != nil && (*riid == iidIUnknown || *riid == iidIClassFactory) {
		*ppv = this
		return 0
	}
	*ppv = 0
	return eNoInterface
}

func toastFactoryCreateInstance(_ uintptr, outer uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	*ppv = 0
	if outer != 0 {
		return classENoAggr
	}
	return toastActivatorQI(uintptr(unsafe.Pointer(&globalToastActivatorObj)), riid, ppv)
}

func toastFactoryLockServer(_, _ uintptr) uintptr { return 0 }

func toastActivatorQI(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	if riid != nil && (*riid == iidIUnknown || *riid == iidINotificationActivationCallback) {
		*ppv = this
		return 0
	}
	*ppv = 0
	return eNoInterface
}

func toastActivatorActivate(_ uintptr, _ uintptr, invokedArgs *uint16, _ uintptr, _ uintptr) uintptr {
	defer func() {
		if toastDoneCh != nil {
			toastDoneOnce.Do(func() { close(toastDoneCh) })
		}
	}()
	if invokedArgs == nil {
		return 0
	}
	argsStr := windows.UTF16PtrToString(invokedArgs)
	handleToastActivation(toastPaths, argsStr)
	return 0
}

func handleToastActivation(p *paths.Paths, invokedArgs string) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(invokedArgs))
	if err != nil {
		return
	}
	var payload toastLaunchPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Action == "open-updates" {
		toastOpenUpdatesFn(payload.Tag)
		return
	}
	if err := vm.ValidateName(payload.VM); err != nil {
		return
	}
	if p == nil {
		var err error
		p, err = paths.Default()
		if err != nil {
			return
		}
	}
	ipcData, err := os.ReadFile(notifyIPCFile(p, payload.VM, payload.Desktop))
	if err == nil {
		var ipc notifyIPCInfo
		if json.Unmarshal(ipcData, &ipc) == nil && ipc.ClientPID > 0 && clientProcessAlive(ipc.ClientPID) {
			allowSetForegroundWindow(ipc.ClientPID)
			resp, ok := callNotifyIPC(ipc, payload.ID, payload.App)
			if ok {
				focusWindowsClientWindow(resp.ClientPID, payload.VM, resp.Title, firstNonEmpty(resp.App, payload.App))
			} else {
				focusWindowsClientWindow(ipc.ClientPID, payload.VM, "", payload.App)
			}
			return
		}
	}
	// If the Xpra client is no longer running when the user clicked an older
	// notification in Notification Center, reconnect to the VM's windows.
	cliPath := toastCLIPath()
	if cliPath == "" {
		return
	}
	args := []string{"app", "attach", payload.VM}
	if payload.Desktop {
		args = []string{"desktop", payload.VM, "--modern"}
	}
	cmd := exec.Command(cliPath, args...)
	detachClient(cmd)
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

func callNotifyIPC(ipc notifyIPCInfo, id uint32, app string) (notifyIPCResp, bool) {
	conn, err := net.DialTimeout("tcp", ipc.Addr, 700*time.Millisecond)
	if err != nil {
		return notifyIPCResp{}, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1200 * time.Millisecond))
	if err := json.NewEncoder(conn).Encode(notifyIPCReq{Token: ipc.Token, ID: id, App: app}); err != nil {
		return notifyIPCResp{}, false
	}
	var resp notifyIPCResp
	if err := json.NewDecoder(io.LimitReader(conn, 8192)).Decode(&resp); err != nil {
		return notifyIPCResp{}, false
	}
	return resp, true
}

// RunToastActivator runs the out-of-process COM toast callback server
// without requiring CLI dispatch or a console window.
func RunToastActivator() int {
	return cmdAppToastActivate(nil, nil)
}

// cmdAppToastActivate serves the out-of-process COM callback invoked by
// Windows when a PVM toast notification is clicked. It runs on a fresh OS
// thread because Wails package init may already have initialized the main
// thread as COM STA (which would make CoInitializeEx(MTA) return
// RPC_E_CHANGED_MODE).
func cmdAppToastActivate(p *paths.Paths, _ []string) int {
	res := make(chan int, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		toastPaths = p
		toastDoneCh = make(chan struct{})

		hr, _, _ := procCoInitializeEx.Call(0, coinitMultiThread)
		if int32(hr) < 0 {
			res <- 1
			return
		}
		defer procCoUninitialize.Call()

		var cookie uint32
		hr, _, _ = procCoRegisterClassObject.Call(
			uintptr(unsafe.Pointer(&clsidPVMToastActivator)),
			uintptr(unsafe.Pointer(&globalToastFactoryObj)),
			clsctxLocalServer,
			regclsMultipleUse,
			uintptr(unsafe.Pointer(&cookie)),
		)
		if int32(hr) < 0 {
			res <- 1
			return
		}
		defer procCoRevokeClassObject.Call(uintptr(cookie))

		select {
		case <-toastDoneCh:
			time.Sleep(150 * time.Millisecond)
		case <-time.After(10 * time.Second):
		}
		res <- 0
	}()
	return <-res
}
