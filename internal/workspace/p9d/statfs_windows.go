//go:build windows

package p9d

import "golang.org/x/sys/windows"

type fsStats struct {
	blocks uint64
	bfree  uint64
	bavail uint64
	files  uint64
	ffree  uint64
}

func statfsRoot(rootPath string, bsize uint32) (fsStats, error) {
	p, err := windows.UTF16PtrFromString(rootPath)
	if err != nil {
		return fsStats{}, err
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return fsStats{}, err
	}
	bs := uint64(bsize)
	if bs == 0 {
		bs = 4096
	}
	return fsStats{
		blocks: total / bs,
		bfree:  free / bs,
		bavail: avail / bs,
	}, nil
}
