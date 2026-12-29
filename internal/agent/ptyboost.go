package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	ptyBoostNice     = -5
	ptyBoostInterval = 250 * time.Millisecond
)

type ptyBooster struct {
	ptsDir  string
	procDir string
	fgPgrp  func(ptsPath string) (int, error)
	uidOf   func(procPIDDir string) (int, bool)
	setPrio func(tid int, nice int) error
	boosted map[int]int // pid -> sid
}

func isNumericName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

// parseProcStat extracts ppid, pgrp, sid, and nice from /proc/<pid>/stat.
// It anchors on the last ')' so comm values containing spaces or parentheses
// are parsed safely.
func parseProcStat(data string) (ppid, pgrp, sid, nice int, ok bool) {
	idx := strings.LastIndexByte(data, ')')
	if idx < 0 || idx+1 >= len(data) {
		return 0, 0, 0, 0, false
	}
	fields := strings.Fields(data[idx+1:])
	if len(fields) <= 16 {
		return 0, 0, 0, 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, 0, 0, false
	}
	pgrp, err = strconv.Atoi(fields[2])
	if err != nil {
		return 0, 0, 0, 0, false
	}
	sid, err = strconv.Atoi(fields[3])
	if err != nil {
		return 0, 0, 0, 0, false
	}
	nice, err = strconv.Atoi(fields[16])
	if err != nil {
		return 0, 0, 0, 0, false
	}
	return ppid, pgrp, sid, nice, true
}

func (b *ptyBooster) readStat(path string) (ppid, pgrp, sid, nice int, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, 0, 0, false
	}
	return parseProcStat(string(data))
}

func (b *ptyBooster) restorePID(pid int) {
	pidStr := strconv.Itoa(pid)
	taskDir := filepath.Join(b.procDir, pidStr, "task")
	seenMain := false
	if entries, err := os.ReadDir(taskDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !isNumericName(name) {
				continue
			}
			tid, err := strconv.Atoi(name)
			if err != nil {
				continue
			}
			if tid == pid {
				seenMain = true
			}
			if _, _, _, nice, ok := b.readStat(filepath.Join(taskDir, name, "stat")); ok && nice == ptyBoostNice {
				_ = b.setPrio(tid, 0)
			}
		}
	}
	if !seenMain {
		if _, _, _, nice, ok := b.readStat(filepath.Join(b.procDir, pidStr, "stat")); ok && nice == ptyBoostNice {
			_ = b.setPrio(pid, 0)
		}
	}
}

func (b *ptyBooster) reconcileOnce() {
	if b.boosted == nil {
		b.boosted = map[int]int{}
	}
	ptsEntries, err := os.ReadDir(b.ptsDir)
	if err != nil {
		return
	}
	var numericPTS []string
	for _, e := range ptsEntries {
		if isNumericName(e.Name()) {
			numericPTS = append(numericPTS, e.Name())
		}
	}
	if len(numericPTS) == 0 {
		for oldPID := range b.boosted {
			b.restorePID(oldPID)
		}
		b.boosted = map[int]int{}
		return
	}

	activeFG := map[int]int{}
	activeSIDs := map[int]bool{}
	for _, name := range numericPTS {
		pgrp, err := b.fgPgrp(filepath.Join(b.ptsDir, name))
		if err != nil || pgrp <= 1 {
			continue
		}
		pidStr := strconv.Itoa(pgrp)
		uid, ok := b.uidOf(filepath.Join(b.procDir, pidStr))
		if !ok || uid < 1000 {
			continue
		}
		_, _, sid, _, ok := b.readStat(filepath.Join(b.procDir, pidStr, "stat"))
		if !ok {
			continue
		}
		activeFG[pgrp] = sid
		activeSIDs[sid] = true
	}

	for oldPID := range b.boosted {
		if _, stillActive := activeFG[oldPID]; !stillActive {
			b.restorePID(oldPID)
			delete(b.boosted, oldPID)
		}
	}

	for fgPID, sid := range activeFG {
		pidStr := strconv.Itoa(fgPID)
		taskDir := filepath.Join(b.procDir, pidStr, "task")
		_, _, _, nice, ok := b.readStat(filepath.Join(taskDir, pidStr, "stat"))
		if !ok {
			_, _, _, nice, ok = b.readStat(filepath.Join(b.procDir, pidStr, "stat"))
		}
		if ok && nice > ptyBoostNice {
			_ = b.setPrio(fgPID, ptyBoostNice)
		}
		b.boosted[fgPID] = sid

		if entries, err := os.ReadDir(taskDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if !isNumericName(name) {
					continue
				}
				tid, err := strconv.Atoi(name)
				if err != nil || tid == fgPID {
					continue
				}
				if _, _, _, tnice, ok := b.readStat(filepath.Join(taskDir, name, "stat")); ok && tnice == ptyBoostNice {
					_ = b.setPrio(tid, 0)
				}
			}
		}
	}

	procEntries, err := os.ReadDir(b.procDir)
	if err != nil {
		return
	}
	for _, e := range procEntries {
		name := e.Name()
		if !isNumericName(name) {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		if _, isFG := activeFG[pid]; isFG {
			continue
		}
		pidDir := filepath.Join(b.procDir, name)
		ppid, _, sid, nice, ok := b.readStat(filepath.Join(pidDir, "stat"))
		if !ok || nice != ptyBoostNice {
			continue
		}
		_, ppidIsFG := activeFG[ppid]
		if !activeSIDs[sid] && !ppidIsFG {
			continue
		}
		uid, ok := b.uidOf(pidDir)
		if !ok || uid < 1000 {
			continue
		}
		b.restorePID(pid)
	}
}
