//go:build linux

package agent

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/huangzheng2016/pvm/internal/workspace/p9d"
)

func open9PMountConn() io.ReadWriteCloser {
	return newMount9PConn(mount9PLinux, mount9PHandshakeTimeout)
}

func mount9PLinux(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
	if err := os.MkdirAll("/workspace", 0o755); err != nil {
		return nil, fmt.Errorf("mkdir /workspace: %w", err)
	}
	if req.UID > 0 {
		if err := os.Chown("/workspace", req.UID, req.GID); err != nil {
			return nil, fmt.Errorf("chown /workspace: %w", err)
		}
	}

	_ = syscall.Unmount(req.GuestPath, syscall.MNT_DETACH)

	if err := os.MkdirAll(req.GuestPath, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", req.GuestPath, err)
	}
	if req.UID > 0 {
		if err := os.Chown(req.GuestPath, req.UID, req.GID); err != nil {
			return nil, fmt.Errorf("chown %s: %w", req.GuestPath, err)
		}
	}

	_ = exec.Command("modprobe", "-q", "9p", "9pnet_fd").Run()

	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("socketpair: %w", err)
	}
	kfd, ufd := fds[0], fds[1]
	ufile := os.NewFile(uintptr(ufd), "pvm-9p")
	done := make(chan struct{})

	go func() {
		defer close(done)
		flags := uintptr(syscall.MS_NOSUID | syscall.MS_NODEV)
		if req.ReadOnly {
			flags |= syscall.MS_RDONLY
		}
		opts := fmt.Sprintf("trans=fd,rfdno=%d,wfdno=%d,version=9p2000.L,access=any,dfltuid=%d,dfltgid=%d,noxattr,ignoreqv,cache=mmap,msize=%d", kfd, kfd, req.UID, req.GID, msize)
		err := syscall.Mount("pvm-"+id, req.GuestPath, "9p", flags, opts)
		_ = syscall.Close(kfd)
		if err != nil {
			log.Printf("agent: mount 9p %s: %v", req.GuestPath, err)
			_ = ufile.Close()
		}
	}()

	return p9d.NewGuestProxy(&linux9PBackend{
		ufile:     ufile,
		ufd:       ufd,
		guestPath: req.GuestPath,
		mountDone: done,
	}, p9d.DefaultGuestCacheTTL), nil
}

type linux9PBackend struct {
	ufile     *os.File
	ufd       int
	guestPath string
	mountDone <-chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func (b *linux9PBackend) Read(p []byte) (int, error)  { return b.ufile.Read(p) }
func (b *linux9PBackend) Write(p []byte) (int, error) { return b.ufile.Write(p) }

func (b *linux9PBackend) CloseWrite() error {
	return syscall.Shutdown(b.ufd, syscall.SHUT_WR)
}

func (b *linux9PBackend) Close() error {
	b.closeOnce.Do(func() {
		_ = syscall.Shutdown(b.ufd, syscall.SHUT_RDWR)
		b.closeErr = b.ufile.Close()
		select {
		case <-b.mountDone:
		case <-time.After(3 * time.Second):
		}
		_ = syscall.Unmount(b.guestPath, syscall.MNT_DETACH)
	})
	return b.closeErr
}
