//go:build linux

package agent

import (
	"log"
	"os"
	"syscall"
	"time"
	"unsafe"
)

func linuxFGPgrp(ptsPath string) (int, error) {
	fd, err := syscall.Open(ptsPath, syscall.O_RDONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	var pgrp int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&pgrp))); errno != 0 {
		return 0, errno
	}
	return int(pgrp), nil
}

func linuxUIDOf(dir string) (int, bool) {
	fi, err := os.Stat(dir)
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return int(st.Uid), true
}

func linuxSetPrio(tid int, nice int) error {
	return syscall.Setpriority(syscall.PRIO_PROCESS, tid, nice)
}

func startPTYBooster() {
	b := &ptyBooster{
		ptsDir:  "/dev/pts",
		procDir: "/proc",
		fgPgrp:  linuxFGPgrp,
		uidOf:   linuxUIDOf,
		setPrio: linuxSetPrio,
		boosted: map[int]int{},
	}
	go func() {
		ticker := time.NewTicker(ptyBoostInterval)
		defer ticker.Stop()
		for range ticker.C {
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("agent: ptyboost panic: %v", r)
					}
				}()
				b.reconcileOnce()
			}()
		}
	}()
}
