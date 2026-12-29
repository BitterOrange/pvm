package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func formatProcStat(pid int, comm string, ppid, pgrp, sid, nice int) string {
	// Fields after ')' start at state (index 0), ppid (1), pgrp (2), sid (3), ..., nice (16).
	return fmt.Sprintf("%d (%s) R %d %d %d 0 0 0 0 0 0 0 0 0 0 0 %d %d 1 0 0 0 0\n",
		pid, comm, ppid, pgrp, sid, 20+nice, nice)
}

func writeProcEntry(t *testing.T, procDir string, pid int, comm string, ppid, pgrp, sid, nice int) {
	t.Helper()
	pidDir := filepath.Join(procDir, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(pidDir, "task", strconv.Itoa(pid)), 0o755); err != nil {
		t.Fatal(err)
	}
	stat := formatProcStat(pid, comm, ppid, pgrp, sid, nice)
	if err := os.WriteFile(filepath.Join(pidDir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "task", strconv.Itoa(pid), "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeProcTask(t *testing.T, procDir string, pid, tid int, comm string, ppid, pgrp, sid, nice int) {
	t.Helper()
	taskDir := filepath.Join(procDir, strconv.Itoa(pid), "task", strconv.Itoa(tid))
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stat := formatProcStat(tid, comm, ppid, pgrp, sid, nice)
	if err := os.WriteFile(filepath.Join(taskDir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseProcStat(t *testing.T) {
	stat := formatProcStat(12629, "claude (main)", 12601, 12629, 12600, 0)
	ppid, pgrp, sid, nice, ok := parseProcStat(stat)
	if !ok {
		t.Fatal("expected parseProcStat to succeed")
	}
	if ppid != 12601 || pgrp != 12629 || sid != 12600 || nice != 0 {
		t.Fatalf("unexpected values: ppid=%d pgrp=%d sid=%d nice=%d", ppid, pgrp, sid, nice)
	}
}

func TestPTYBoosterReconcile(t *testing.T) {
	root := t.TempDir()
	ptsDir := filepath.Join(root, "pts")
	procDir := filepath.Join(root, "proc")
	if err := os.MkdirAll(ptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(procDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create numeric pts/0 and non-numeric pts/ptmx.
	if err := os.WriteFile(filepath.Join(ptsDir, "0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ptsDir, "ptmx"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Synthetic processes:
	// - 12601: bash (uid 1000, sid 12600)
	// - 12629: claude (main) (uid 1000, ppid 12601, pgrp 12629, sid 12600, nice 0)
	//   - task 12630: Bun Pool (inherited nice -5)
	//   - task 12631: Bun Pool (inherited nice -5)
	// - 13001: child (uid 1000, ppid 12629, own pgrp 13001, sid 12600, inherited nice -5)
	// - 500: root daemon (uid 0, sid 12600, nice -5) - must never be touched
	// - 600: root fg candidate on pts/1 (uid 0, sid 600, nice 0) - must never be boosted
	writeProcEntry(t, procDir, 12601, "bash", 12600, 12601, 12600, 0)
	writeProcEntry(t, procDir, 12629, "claude (main)", 12601, 12629, 12600, 0)
	writeProcTask(t, procDir, 12629, 12630, "Bun Pool", 12601, 12629, 12600, -5)
	writeProcTask(t, procDir, 12629, 12631, "Bun Pool", 12601, 12629, 12600, -5)
	writeProcEntry(t, procDir, 13001, "worker", 12629, 13001, 12600, -5)
	writeProcEntry(t, procDir, 500, "root-helper", 1, 500, 12600, -5)
	writeProcEntry(t, procDir, 600, "root-shell", 1, 600, 600, 0)

	if err := os.WriteFile(filepath.Join(ptsDir, "1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	fgByPTS := map[string]int{
		filepath.Join(ptsDir, "0"): 12629,
		filepath.Join(ptsDir, "1"): 600,
	}
	uids := map[string]int{
		filepath.Join(procDir, "12601"): 1000,
		filepath.Join(procDir, "12629"): 1000,
		filepath.Join(procDir, "13001"): 1000,
		filepath.Join(procDir, "500"):   0,
		filepath.Join(procDir, "600"):   0,
	}

	prios := map[int]int{}
	// Reflect priority changes back into the synthetic stat files so subsequent
	// reconciles observe the updated nice values.
	updateStatNice := func(tid, nice int) {
		for _, pid := range []int{12601, 12629, 13001, 500, 600} {
			taskStat := filepath.Join(procDir, strconv.Itoa(pid), "task", strconv.Itoa(tid), "stat")
			if _, err := os.Stat(taskStat); err == nil {
				comm := "proc"
				ppid, pgrp, sid := 1, pid, 12600
				if pid == 12629 {
					comm = "claude (main)"
					ppid, pgrp, sid = 12601, 12629, 12600
				} else if pid == 13001 {
					comm = "worker"
					ppid, pgrp, sid = 12629, 13001, 12600
				}
				s := formatProcStat(tid, comm, ppid, pgrp, sid, nice)
				_ = os.WriteFile(taskStat, []byte(s), 0o644)
				if tid == pid {
					_ = os.WriteFile(filepath.Join(procDir, strconv.Itoa(pid), "stat"), []byte(s), 0o644)
				}
			}
		}
	}

	b := &ptyBooster{
		ptsDir:  ptsDir,
		procDir: procDir,
		fgPgrp: func(ptsPath string) (int, error) {
			return fgByPTS[ptsPath], nil
		},
		uidOf: func(procPIDDir string) (int, bool) {
			u, ok := uids[procPIDDir]
			return u, ok
		},
		setPrio: func(tid int, nice int) error {
			prios[tid] = nice
			updateStatNice(tid, nice)
			return nil
		},
		boosted: map[int]int{},
	}

	// Pass 1: boost main thread 12629, demote Bun Pool threads and child 13001,
	// leave root processes 500 and 600 untouched.
	b.reconcileOnce()

	if got, ok := prios[12629]; !ok || got != ptyBoostNice {
		t.Fatalf("expected 12629 boosted to %d, got %d (present=%v)", ptyBoostNice, got, ok)
	}
	for _, tid := range []int{12630, 12631, 13001} {
		if got, ok := prios[tid]; !ok || got != 0 {
			t.Fatalf("expected %d demoted to 0, got %d (present=%v)", tid, got, ok)
		}
	}
	for _, rootPID := range []int{500, 600} {
		if got, ok := prios[rootPID]; ok {
			t.Fatalf("expected root pid %d untouched, got %d", rootPID, got)
		}
	}

	// Pass 2: switch foreground pgrp on pts/0 to bash (12601); 12629 must be restored to 0.
	fgByPTS[filepath.Join(ptsDir, "0")] = 12601
	b.reconcileOnce()

	if got := prios[12629]; got != 0 {
		t.Fatalf("expected 12629 restored to 0 after fg switch, got %d", got)
	}
	if got := prios[12601]; got != ptyBoostNice {
		t.Fatalf("expected 12601 boosted to %d after fg switch, got %d", ptyBoostNice, got)
	}

	// Pass 3: empty /dev/pts; 12601 must be restored to 0 and boosted cleared.
	if err := os.Remove(filepath.Join(ptsDir, "0")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(ptsDir, "1")); err != nil {
		t.Fatal(err)
	}
	b.reconcileOnce()

	if got := prios[12601]; got != 0 {
		t.Fatalf("expected 12601 restored to 0 when pts empty, got %d", got)
	}
	if len(b.boosted) != 0 {
		t.Fatalf("expected boosted map empty, got %v", b.boosted)
	}
}
