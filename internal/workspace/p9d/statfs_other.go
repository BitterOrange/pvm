//go:build !windows

package p9d

import "syscall"

type fsStats struct {
	blocks uint64
	bfree  uint64
	bavail uint64
	files  uint64
	ffree  uint64
}

func statfsRoot(rootPath string, bsize uint32) (fsStats, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(rootPath, &st); err != nil {
		return fsStats{}, err
	}
	bs := uint64(bsize)
	if bs == 0 {
		bs = 4096
	}
	hostBS := uint64(st.Bsize)
	return fsStats{
		blocks: st.Blocks * hostBS / bs,
		bfree:  st.Bfree * hostBS / bs,
		bavail: st.Bavail * hostBS / bs,
		files:  st.Files,
		ffree:  st.Ffree,
	}, nil
}
