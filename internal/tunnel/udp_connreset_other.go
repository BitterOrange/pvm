//go:build !windows

package tunnel

import "net"

func disableUDPConnReset(*net.UDPConn) {}
