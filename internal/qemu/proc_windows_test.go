//go:build windows

package qemu

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// After a reboot Windows hands a recorded qemu PID to another process,
// which may be a protected service this user cannot query. Such a PID must
// read as not running, or the VM stays "running" and never starts again.
func TestProtectedPIDIsNotOurVesperlane(t *testing.T) {
	out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq lsass.exe", "/FO", "CSV", "/NH").Output()
	if err != nil {
		t.Skip("tasklist:", err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(fields) < 2 {
		t.Skip("no lsass.exe")
	}
	pid, err := strconv.Atoi(strings.Trim(fields[1], `"`))
	if err != nil || pid <= 0 {
		t.Skip("cannot read the pid of lsass.exe")
	}
	if _, err := IdentityOf(pid); err != errNoProc {
		t.Fatalf("IdentityOf(protected pid) = %v; want errNoProc", err)
	}
	rec := &ProcIdentity{PID: pid, Started: "1797190195517250200", Comm: "qemu-system-x86_64.exe", State: "R"}
	if rec.Alive() {
		t.Fatal("a recorded qemu whose PID now belongs to a protected process reads as alive")
	}
	st := &RunState{PID: pid, Ident: rec}
	if match, err := verifyProcessIdentity(st); err != nil || match {
		t.Fatalf("verifyProcessIdentity = %v, %v; want no match, no error", match, err)
	}
	if err := ApplyPower(pid, rec.Started, nil, PowerEco, HostCores{}); err == nil {
		t.Fatal("ApplyPower changed a process that is not the recorded qemu")
	}
}
