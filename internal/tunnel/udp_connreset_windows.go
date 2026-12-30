//go:build windows

package tunnel

import (
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// disableUDPConnReset suppresses WSAECONNRESET on connected UDP sockets after
// an ICMP Port Unreachable reply from the remote host.
func disableUDPConnReset(conn *net.UDPConn) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		var inbuf uint32
		var bytesReturned uint32
		_ = windows.WSAIoctl(
			windows.Handle(fd),
			syscall.SIO_UDP_CONNRESET,
			(*byte)(unsafe.Pointer(&inbuf)),
			uint32(unsafe.Sizeof(inbuf)),
			nil,
			0,
			&bytesReturned,
			nil,
			0,
		)
	})
}
