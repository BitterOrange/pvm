//go:build windows

package daemon

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestWindowsTaskIsPerUser(t *testing.T) {
	def := windowsTaskWithConhost(`HOST\dev & co`, `C:\Windows\System32\conhost.exe`, `C:\Program Files\pvm\pvm.exe`)
	if def[0] != 0xFF || def[1] != 0xFE || len(def)%2 != 0 {
		t.Fatalf("not UTF-16LE with a byte order mark")
	}
	u := make([]uint16, 0, len(def)/2-1)
	for i := 2; i < len(def); i += 2 {
		u = append(u, uint16(def[i])|uint16(def[i+1])<<8)
	}
	text := string(utf16.Decode(u))
	for _, want := range []string{
		`<LogonTrigger><Enabled>true</Enabled><UserId>HOST\dev &amp; co</UserId></LogonTrigger>`,
		`<LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel>`,
		`<Command>C:\Windows\System32\conhost.exe</Command><Arguments>--headless &#34;C:\Program Files\pvm\pvm.exe&#34; daemon start --at-login</Arguments>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("task definition lacks %s:\n%s", want, text)
		}
	}
}

func TestTaskCommandKeepsTheInstalledProgram(t *testing.T) {
	def := decodeUTF16(windowsTaskWithConhost(`HOST\dev`, `C:\Windows\System32\conhost.exe`, `C:\Program Files\pvm & co\pvm.exe`))
	if got := taskCommand(def); got != `C:\Program Files\pvm & co\pvm.exe` {
		t.Fatalf("command = %q", got)
	}
	if !taskIsHeadless(def) {
		t.Fatal("new task should be recognized as headless")
	}
	if serviceState(def) != ServiceCurrent {
		t.Fatal("a task with --at-login is current")
	}

	// Legacy direct pvm.exe task with --at-login: still ServiceCurrent, not headless.
	legacyCurrent := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Actions Context="Author">
    <Exec><Command>C:\Program Files\pvm\pvm.exe</Command><Arguments>daemon start --at-login</Arguments></Exec>
  </Actions>
</Task>`
	if got := taskCommand(legacyCurrent); got != `C:\Program Files\pvm\pvm.exe` {
		t.Fatalf("legacy current command = %q", got)
	}
	if serviceState(legacyCurrent) != ServiceCurrent {
		t.Fatal("legacy task with --at-login is current")
	}
	if taskIsHeadless(legacyCurrent) {
		t.Fatal("legacy direct task must not be reported as headless")
	}

	// Old direct pvm.exe task without --at-login: ServiceOld and not headless.
	old := strings.Replace(legacyCurrent, "daemon start --at-login", "daemon start", 1)
	if serviceState(old) != ServiceOld || taskCommand(old) != `C:\Program Files\pvm\pvm.exe` || taskIsHeadless(old) {
		t.Fatal("a task without --at-login is old and not headless")
	}
}
