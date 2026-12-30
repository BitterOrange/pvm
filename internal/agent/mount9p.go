package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/workspace"
)

const (
	mount9PDefaultMSize      = 131072
	mount9PMinMSize          = 4096
	mount9PMaxMSize          = 262144
	mount9PMaxHandshakeBytes = 4096
	mount9PHandshakeTimeout  = 10 * time.Second
)

var (
	errMount9PHandshakeTooLong = fmt.Errorf("9p handshake line exceeds %d bytes", mount9PMaxHandshakeBytes)
	errMount9PHandshakeTimeout = errors.New("9p handshake timed out")
)

type mount9PRequest struct {
	GuestPath string `json:"guest_path"`
	UID       int    `json:"uid"`
	GID       int    `json:"gid"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	MSize     int    `json:"msize,omitempty"`
}

func validateMount9PRequest(req mount9PRequest) (id string, msize int, err error) {
	if !strings.HasPrefix(req.GuestPath, "/workspace/") {
		return "", 0, fmt.Errorf("invalid guest path %q: must be /workspace/<id>", req.GuestPath)
	}
	id = strings.TrimPrefix(req.GuestPath, "/workspace/")
	if err := workspace.ValidID(id); err != nil {
		return "", 0, fmt.Errorf("invalid guest path %q: %w", req.GuestPath, err)
	}
	if req.UID < 0 || req.GID < 0 {
		return "", 0, fmt.Errorf("invalid uid/gid %d:%d: must be non-negative", req.UID, req.GID)
	}
	msize = req.MSize
	if msize <= 0 {
		msize = mount9PDefaultMSize
	} else if msize < mount9PMinMSize {
		msize = mount9PMinMSize
	} else if msize > mount9PMaxMSize {
		msize = mount9PMaxMSize
	}
	return id, msize, nil
}

func parseMount9PHandshake(line []byte) (mount9PRequest, string, int, error) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	var req mount9PRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return mount9PRequest{}, "", 0, fmt.Errorf("invalid 9p handshake json: %w", err)
	}
	id, msize, err := validateMount9PRequest(req)
	if err != nil {
		return mount9PRequest{}, "", 0, err
	}
	return req, id, msize, nil
}

func sanitizeMount9PErr(err error) string {
	s := strings.ReplaceAll(err.Error(), "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

type mount9PBackend interface {
	io.ReadWriteCloser
	CloseWrite() error
}

type mount9PMountFunc func(req mount9PRequest, id string, msize int) (mount9PBackend, error)

type mount9PState int

const (
	mount9PStateHandshake mount9PState = iota
	mount9PStateMounting
	mount9PStateMounted
	mount9PStateFailed
	mount9PStateClosed
)

type mount9PConn struct {
	mounter mount9PMountFunc
	timer   *time.Timer

	mu           sync.Mutex
	cond         *sync.Cond
	state        mount9PState
	handshakeBuf []byte
	replyBuf     []byte
	replyErr     error
	backend      mount9PBackend
	writeClosed  bool
}

func newMount9PConn(mounter mount9PMountFunc, timeout time.Duration) *mount9PConn {
	c := &mount9PConn{
		mounter: mounter,
		state:   mount9PStateHandshake,
	}
	c.cond = sync.NewCond(&c.mu)
	if timeout > 0 {
		c.timer = time.AfterFunc(timeout, c.onHandshakeTimeout)
	}
	return c
}

func (c *mount9PConn) onHandshakeTimeout() {
	c.mu.Lock()
	if c.state == mount9PStateHandshake {
		c.failLocked(errMount9PHandshakeTimeout)
	}
	c.mu.Unlock()
}

func (c *mount9PConn) failLocked(err error) {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.handshakeBuf = nil
	c.replyErr = err
	c.replyBuf = []byte("ERR " + sanitizeMount9PErr(err) + "\n")
	c.state = mount9PStateFailed
	c.cond.Broadcast()
}

func (c *mount9PConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	for len(c.replyBuf) == 0 && (c.state == mount9PStateHandshake || c.state == mount9PStateMounting) {
		c.cond.Wait()
	}
	if len(c.replyBuf) > 0 {
		n := copy(p, c.replyBuf)
		c.replyBuf = c.replyBuf[n:]
		c.mu.Unlock()
		return n, nil
	}
	switch c.state {
	case mount9PStateFailed:
		err := c.replyErr
		c.mu.Unlock()
		return 0, err
	case mount9PStateClosed:
		c.mu.Unlock()
		return 0, io.EOF
	case mount9PStateMounted:
		b := c.backend
		c.mu.Unlock()
		return b.Read(p)
	default:
		c.mu.Unlock()
		return 0, io.EOF
	}
}

func (c *mount9PConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.writeClosed || c.state == mount9PStateClosed {
		c.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if c.state == mount9PStateFailed {
		err := c.replyErr
		c.mu.Unlock()
		return 0, err
	}
	if c.state == mount9PStateMounted {
		b := c.backend
		c.mu.Unlock()
		return b.Write(p)
	}
	if c.state != mount9PStateHandshake {
		c.mu.Unlock()
		return 0, io.ErrClosedPipe
	}

	nl := bytes.IndexByte(p, '\n')
	if nl < 0 {
		if len(c.handshakeBuf)+len(p) > mount9PMaxHandshakeBytes {
			c.failLocked(errMount9PHandshakeTooLong)
			c.mu.Unlock()
			return 0, errMount9PHandshakeTooLong
		}
		c.handshakeBuf = append(c.handshakeBuf, p...)
		c.mu.Unlock()
		return len(p), nil
	}

	if len(c.handshakeBuf)+nl > mount9PMaxHandshakeBytes {
		c.failLocked(errMount9PHandshakeTooLong)
		c.mu.Unlock()
		return 0, errMount9PHandshakeTooLong
	}

	line := make([]byte, len(c.handshakeBuf)+nl)
	copy(line, c.handshakeBuf)
	copy(line[len(c.handshakeBuf):], p[:nl])
	c.handshakeBuf = nil
	rest := append([]byte(nil), p[nl+1:]...)
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}

	req, id, msize, err := parseMount9PHandshake(line)
	if err != nil {
		c.failLocked(err)
		c.mu.Unlock()
		return 0, err
	}

	c.state = mount9PStateMounting
	mounter := c.mounter
	c.mu.Unlock()

	backend, err := mounter(req, id, msize)
	if err != nil {
		c.mu.Lock()
		if c.state == mount9PStateMounting {
			c.failLocked(err)
		}
		c.mu.Unlock()
		return 0, err
	}

	c.mu.Lock()
	if c.state != mount9PStateMounting {
		c.mu.Unlock()
		_ = backend.Close()
		return 0, io.ErrClosedPipe
	}
	c.backend = backend
	c.replyBuf = []byte("OK\n")
	c.state = mount9PStateMounted
	c.cond.Broadcast()
	c.mu.Unlock()

	if len(rest) > 0 {
		if _, err := backend.Write(rest); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (c *mount9PConn) CloseWrite() error {
	c.mu.Lock()
	c.writeClosed = true
	b := c.backend
	mounted := c.state == mount9PStateMounted
	c.cond.Broadcast()
	c.mu.Unlock()
	if mounted && b != nil {
		return b.CloseWrite()
	}
	return nil
}

func (c *mount9PConn) Close() error {
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	b := c.backend
	c.backend = nil
	c.state = mount9PStateClosed
	c.cond.Broadcast()
	c.mu.Unlock()
	if b != nil {
		return b.Close()
	}
	return nil
}
