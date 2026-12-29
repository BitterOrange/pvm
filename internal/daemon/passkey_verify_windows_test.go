//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestWindowsHelloInteropCompilesAndProbes(t *testing.T) {
	script := `
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition $env:PVM_PK_INTEROP_CS
$hr = [PvmHelloInterop]::ProbeFactory()
Write-Output ("HR=" + $hr)
if ($hr -ne 0) { exit 3 }
`
	cmd := exec.Command("powershell.exe",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Sta",
		"-EncodedCommand", encodeUTF16LEBase64(script),
	)
	cmd.Env = append(os.Environ(), "PVM_PK_INTEROP_CS="+winHelloInteropCS)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ProbeFactory failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "HR=0") {
		t.Fatalf("unexpected ProbeFactory output: %s", out)
	}
}
