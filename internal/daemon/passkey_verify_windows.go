//go:build windows

package daemon

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"unicode/utf16"

	"github.com/huangzheng2016/pvm/internal/fido2"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const winHelloInteropCS = `
using System;
using System.Runtime.InteropServices;

public static class PvmHelloInterop {
    [ComImport]
    [Guid("39E050C3-4E74-441A-8DC0-B81104DF949C")]
    [InterfaceType(ComInterfaceType.InterfaceIsIInspectable)]
    public interface IUserConsentVerifierInterop {
        [PreserveSig]
        int RequestVerificationForWindowAsync(IntPtr appWindow, IntPtr messageHString, [In] ref Guid riid, out IntPtr asyncOp);
    }

    [DllImport("combase.dll", ExactSpelling = true, PreserveSig = true)]
    public static extern int RoGetActivationFactory(IntPtr activatableClassId, [In] ref Guid iid, out IntPtr factory);

    [DllImport("combase.dll", ExactSpelling = true, PreserveSig = true)]
    public static extern int WindowsCreateString([MarshalAs(UnmanagedType.LPWStr)] string sourceString, uint length, out IntPtr hstring);

    [DllImport("combase.dll", ExactSpelling = true, PreserveSig = true)]
    public static extern int WindowsDeleteString(IntPtr hstring);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool SetForegroundWindow(IntPtr hWnd);

    public static int ProbeFactory() {
        IntPtr hs;
        string cls = "Windows.Security.Credentials.UI.UserConsentVerifier";
        int hr = WindowsCreateString(cls, (uint)cls.Length, out hs);
        if (hr != 0) return hr;
        try {
            Guid iid = new Guid("39E050C3-4E74-441A-8DC0-B81104DF949C");
            IntPtr fac;
            hr = RoGetActivationFactory(hs, ref iid, out fac);
            if (hr == 0 && fac != IntPtr.Zero) Marshal.Release(fac);
            return hr;
        } finally {
            WindowsDeleteString(hs);
        }
    }

    public static object RequestForWindow(IntPtr hwnd, string msg, Guid asyncOpIid) {
        IntPtr clsHs = IntPtr.Zero;
        IntPtr msgHs = IntPtr.Zero;
        IntPtr facPtr = IntPtr.Zero;
        IntPtr opPtr = IntPtr.Zero;
        try {
            string cls = "Windows.Security.Credentials.UI.UserConsentVerifier";
            int hr = WindowsCreateString(cls, (uint)cls.Length, out clsHs);
            if (hr != 0) Marshal.ThrowExceptionForHR(hr);
            hr = WindowsCreateString(msg ?? "", (uint)(msg ?? "").Length, out msgHs);
            if (hr != 0) Marshal.ThrowExceptionForHR(hr);
            Guid iid = new Guid("39E050C3-4E74-441A-8DC0-B81104DF949C");
            hr = RoGetActivationFactory(clsHs, ref iid, out facPtr);
            if (hr != 0) Marshal.ThrowExceptionForHR(hr);
            var interop = (IUserConsentVerifierInterop)Marshal.GetObjectForIUnknown(facPtr);
            Guid opIid = asyncOpIid;
            hr = interop.RequestVerificationForWindowAsync(hwnd, msgHs, ref opIid, out opPtr);
            if (hr != 0) Marshal.ThrowExceptionForHR(hr);
            return Marshal.GetObjectForIUnknown(opPtr);
        } finally {
            if (opPtr != IntPtr.Zero) Marshal.Release(opPtr);
            if (facPtr != IntPtr.Zero) Marshal.Release(facPtr);
            if (msgHs != IntPtr.Zero) WindowsDeleteString(msgHs);
            if (clsHs != IntPtr.Zero) WindowsDeleteString(clsHs);
        }
    }
}
`

const winPasskeyVerifyPS = `
$ErrorActionPreference = 'Stop'
$title = $env:PVM_PK_TITLE
$msg   = $env:PVM_PK_MSG

function Await-WinRT($op, $resultType) {
    $asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
        $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and
        $_.GetParameters()[0].ParameterType.Name -like 'IAsyncOperation*'
    })[0].MakeGenericMethod($resultType)
    $task = $asTask.Invoke($null, @($op))
    $task.Wait() | Out-Null
    return $task.Result
}

function New-AsTaskMethod($resultType) {
    return ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
        $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and
        $_.GetParameters()[0].ParameterType.Name -like 'IAsyncOperation*'
    })[0].MakeGenericMethod($resultType)
}

Add-Type -AssemblyName System.Windows.Forms
$useFallback = $false
try {
    [void][System.Reflection.Assembly]::LoadWithPartialName('System.Runtime.WindowsRuntime')
    Add-Type -TypeDefinition $env:PVM_PK_INTEROP_CS
    $ucvType = [Windows.Security.Credentials.UI.UserConsentVerifier, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $availEnum = [Windows.Security.Credentials.UI.UserConsentVerifierAvailability, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $resEnum = [Windows.Security.Credentials.UI.UserConsentVerificationResult, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $avail = Await-WinRT ($ucvType::CheckAvailabilityAsync()) $availEnum
    if ($avail.ToString() -eq 'Available') {
        $retType = $ucvType.GetMethod('RequestVerificationAsync').ReturnType
        $asTask = New-AsTaskMethod $resEnum
        $script:helloRes = $null
        $script:helloErr = $null
        $script:helloTask = $null

        $form = New-Object System.Windows.Forms.Form
        $form.FormBorderStyle = [System.Windows.Forms.FormBorderStyle]::None
        $form.StartPosition = [System.Windows.Forms.FormStartPosition]::CenterScreen
        $form.Width = 1
        $form.Height = 1
        $form.Opacity = 0.01
        $form.ShowInTaskbar = $false
        $form.TopMost = $true
        $form.Text = $title

        $timer = New-Object System.Windows.Forms.Timer
        $timer.Interval = 40
        $timer.Add_Tick({
            if ($null -eq $script:helloTask) { return }
            if ($script:helloTask.IsCompleted) {
                $timer.Stop()
                if ($script:helloTask.IsFaulted) {
                    $script:helloErr = $script:helloTask.Exception
                } elseif ($script:helloTask.IsCanceled) {
                    $script:helloRes = 'Canceled'
                } else {
                    $script:helloRes = $script:helloTask.Result.ToString()
                }
                $form.Close()
            }
        })
        $form.Add_Shown({
            try {
                [void][PvmHelloInterop]::SetForegroundWindow($form.Handle)
                $form.Activate()
                $op = [PvmHelloInterop]::RequestForWindow($form.Handle, $msg, $retType.GUID)
                $script:helloTask = $asTask.Invoke($null, @($op))
                $timer.Start()
            } catch {
                $script:helloErr = $_
                $form.Close()
            }
        })
        [void]$form.ShowDialog()
        $timer.Dispose()
        $form.Dispose()

        if ($null -ne $script:helloErr) {
            $useFallback = $true
        } elseif ($script:helloRes -eq 'Verified') {
            exit 0
        } elseif ($script:helloRes -eq 'Canceled' -or $script:helloRes -eq 'RetriesExhausted') {
            exit 2
        } else {
            $useFallback = $true
        }
    } else {
        $useFallback = $true
    }
} catch {
    $useFallback = $true
}

if ($useFallback) {
    $owner = New-Object System.Windows.Forms.Form
    $owner.FormBorderStyle = [System.Windows.Forms.FormBorderStyle]::None
    $owner.StartPosition = [System.Windows.Forms.FormStartPosition]::CenterScreen
    $owner.Width = 1
    $owner.Height = 1
    $owner.Opacity = 0.01
    $owner.ShowInTaskbar = $false
    $owner.TopMost = $true
    $owner.Text = $title
    $owner.Show()
    $owner.Activate()
    try {
        [void][PvmHelloInterop]::SetForegroundWindow($owner.Handle)
    } catch {}
    $ans = [System.Windows.Forms.MessageBox]::Show(
        $owner,
        $msg + [Environment]::NewLine + [Environment]::NewLine + 'Allow this request?',
        $title,
        [System.Windows.Forms.MessageBoxButtons]::YesNo,
        [System.Windows.Forms.MessageBoxIcon]::Warning,
        [System.Windows.Forms.MessageBoxDefaultButton]::Button2
    )
    $owner.Close()
    $owner.Dispose()
    if ($ans -eq [System.Windows.Forms.DialogResult]::Yes) { exit 0 }
}
exit 2
`

func encodeUTF16LEBase64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func hostVerifyPasskey(ctx context.Context, req fido2.VerifyRequest) (bool, error) {
	title, msg := formatPasskeyPrompt(req)
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Sta",
		"-EncodedCommand", encodeUTF16LEBase64(winPasskeyVerifyPS),
	)
	fsutil.ConfigureHiddenCmd(cmd)
	cmd.Env = append(os.Environ(),
		"PVM_PK_TITLE="+title,
		"PVM_PK_MSG="+msg,
		"PVM_PK_INTEROP_CS="+winHelloInteropCS,
	)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}
