//go:build !linux

package agent

import (
	"errors"
	"io"
)

var errMount9PUnsupported = errors.New("9p mount is only supported on linux")

func open9PMountConn() io.ReadWriteCloser {
	return unsupported9PConn{}
}

type unsupported9PConn struct{}

func (unsupported9PConn) Read([]byte) (int, error)  { return 0, errMount9PUnsupported }
func (unsupported9PConn) Write([]byte) (int, error) { return 0, errMount9PUnsupported }
func (unsupported9PConn) Close() error              { return nil }
