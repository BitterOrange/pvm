package daemon

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/stream"
)

func attachTestStreamSession(t *testing.T, s *Server, vm string, dial func(target string) (io.ReadWriteCloser, error)) {
	t.Helper()
	h, g := net.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- stream.Serve(g, dial)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := stream.Client(ctx, h)
	if err != nil {
		t.Fatalf("stream.Client: %v", err)
	}
	s.streamState.mu.Lock()
	if s.streamState.sessions == nil {
		s.streamState.sessions = make(map[string]*stream.Session)
	}
	s.streamState.sessions[vm] = sess
	s.streamState.mu.Unlock()
	t.Cleanup(func() {
		s.dropStream(vm)
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Errorf("guest stream session did not exit")
		}
	})
}

func newEchoPipe() io.ReadWriteCloser {
	c1, c2 := net.Pipe()
	go func() {
		_, _ = io.Copy(c2, c2)
		_ = c2.Close()
	}()
	return c1
}

func TestWorkspaceSSHForwardUsesSSHFSWithoutPowerHold(t *testing.T) {
	var mu sync.Mutex
	var targets []string
	s := &Server{}
	attachTestStreamSession(t, s, "dev1", func(target string) (io.ReadWriteCloser, error) {
		mu.Lock()
		targets = append(targets, target)
		mu.Unlock()
		if target != "sshfs" {
			return nil, fmt.Errorf("unexpected target %q", target)
		}
		return newEchoPipe(), nil
	})

	fwd, err := s.startWorkspaceSSHForward("dev1")
	if err != nil {
		t.Fatalf("startWorkspaceSSHForward: %v", err)
	}
	defer fwd.Close()

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd.port()), 5*time.Second)
	if err != nil {
		t.Fatalf("dial forward: %v", err)
	}
	defer conn.Close()

	payload := bytes.Repeat([]byte("a"), 64)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("echo = %q, %v; want %q", got, err, payload)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 1 || targets[0] != "sshfs" {
		t.Fatalf("opened targets = %v, want [sshfs]", targets)
	}
	s.power.mu.Lock()
	defer s.power.mu.Unlock()
	if v := s.power.vms["dev1"]; v != nil && v.holdWhy == reasonInput {
		t.Fatalf("workspace sshfs forward unexpectedly triggered input power hold")
	}
}

func TestWorkspaceSSHForwardFallsBackToTCP22LowPriority(t *testing.T) {
	var mu sync.Mutex
	var targets []string
	s := &Server{}
	attachTestStreamSession(t, s, "dev1", func(target string) (io.ReadWriteCloser, error) {
		mu.Lock()
		targets = append(targets, target)
		mu.Unlock()
		if target == "sshfs" {
			return nil, fmt.Errorf("unknown target %q", target)
		}
		if target != "tcp:22" {
			return nil, fmt.Errorf("unexpected target %q", target)
		}
		return newEchoPipe(), nil
	})

	fwd, err := s.startWorkspaceSSHForward("dev1")
	if err != nil {
		t.Fatalf("startWorkspaceSSHForward: %v", err)
	}
	defer fwd.Close()

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwd.port()), 5*time.Second)
	if err != nil {
		t.Fatalf("dial forward: %v", err)
	}
	defer conn.Close()

	msg := []byte("fallback-ok")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("echo = %q, %v; want %q", got, err, msg)
	}

	// Host session must clear priority on the fallback tcp:22 stream so it
	// does not compete with interactive SSH sessions.
	s.streamState.mu.Lock()
	sess := s.streamState.sessions["dev1"]
	s.streamState.mu.Unlock()
	if sess == nil {
		t.Fatal("missing test stream session")
	}
	if sess.HasPriorityStream() {
		t.Fatalf("fallback workspace tcp:22 stream must not be marked priority")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 2 || targets[0] != "sshfs" || targets[1] != "tcp:22" {
		t.Fatalf("opened targets = %v, want [sshfs tcp:22]", targets)
	}
}

func TestAgentUnitAndSSHDropInPriority(t *testing.T) {
	for _, want := range []string{"Nice=-10", "CPUWeight=1000", "IOSchedulingClass=best-effort", "IOSchedulingPriority=0"} {
		if !strings.Contains(agentUnit, want) {
			t.Errorf("agentUnit missing %q", want)
		}
	}
	for _, want := range []string{"Nice=-5", "CPUWeight=500"} {
		if !strings.Contains(sshPriorityDropIn, want) {
			t.Errorf("sshPriorityDropIn missing %q", want)
		}
	}
}
