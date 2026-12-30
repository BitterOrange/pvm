package agent

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestValidateMount9PRequest(t *testing.T) {
	tests := []struct {
		name      string
		req       mount9PRequest
		wantID    string
		wantMSize int
		wantErr   bool
	}{
		{
			name:      "valid default msize",
			req:       mount9PRequest{GuestPath: "/workspace/dev", UID: 1000, GID: 1000},
			wantID:    "dev",
			wantMSize: mount9PDefaultMSize,
		},
		{
			name:      "valid zero uid/gid",
			req:       mount9PRequest{GuestPath: "/workspace/app-1", UID: 0, GID: 0, MSize: 65536},
			wantID:    "app-1",
			wantMSize: 65536,
		},
		{
			name:      "msize clamped up to min",
			req:       mount9PRequest{GuestPath: "/workspace/dev", UID: 1000, GID: 1000, MSize: 1024},
			wantID:    "dev",
			wantMSize: mount9PMinMSize,
		},
		{
			name:      "msize clamped down to max",
			req:       mount9PRequest{GuestPath: "/workspace/dev", UID: 1000, GID: 1000, MSize: 1048576},
			wantID:    "dev",
			wantMSize: mount9PMaxMSize,
		},
		{
			name:    "negative uid",
			req:     mount9PRequest{GuestPath: "/workspace/dev", UID: -1, GID: 1000},
			wantErr: true,
		},
		{
			name:    "negative gid",
			req:     mount9PRequest{GuestPath: "/workspace/dev", UID: 1000, GID: -1},
			wantErr: true,
		},
		{
			name:    "root workspace dir",
			req:     mount9PRequest{GuestPath: "/workspace", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "trailing slash",
			req:     mount9PRequest{GuestPath: "/workspace/", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "nested path",
			req:     mount9PRequest{GuestPath: "/workspace/a/b", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "path traversal",
			req:     mount9PRequest{GuestPath: "/workspace/..", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "path traversal suffix",
			req:     mount9PRequest{GuestPath: "/workspace/../etc", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "etc path",
			req:     mount9PRequest{GuestPath: "/etc", UID: 0, GID: 0},
			wantErr: true,
		},
		{
			name:    "share path",
			req:     mount9PRequest{GuestPath: "/share/dev", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "uppercase id",
			req:     mount9PRequest{GuestPath: "/workspace/Dev", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "leading dash id",
			req:     mount9PRequest{GuestPath: "/workspace/-dev", UID: 1000, GID: 1000},
			wantErr: true,
		},
		{
			name:    "underscore id",
			req:     mount9PRequest{GuestPath: "/workspace/my_dev", UID: 1000, GID: 1000},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, msize, err := validateMount9PRequest(tc.req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got id=%q msize=%d", id, msize)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if id != tc.wantID || msize != tc.wantMSize {
				t.Fatalf("got id=%q msize=%d, want id=%q msize=%d", id, msize, tc.wantID, tc.wantMSize)
			}
		})
	}
}

type fake9PBackend struct {
	r      *io.PipeReader
	w      *io.PipeWriter
	inR    *io.PipeReader
	inW    *io.PipeWriter
	closed bool
}

func newFake9PBackend() *fake9PBackend {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_, _ = io.Copy(outW, inR)
		_ = outW.Close()
	}()
	return &fake9PBackend{r: outR, w: inW, inR: inR, inW: inW}
}

func (f *fake9PBackend) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fake9PBackend) Write(p []byte) (int, error) { return f.w.Write(p) }
func (f *fake9PBackend) CloseWrite() error           { return f.w.Close() }
func (f *fake9PBackend) Close() error {
	f.closed = true
	_ = f.w.Close()
	return f.r.Close()
}

func TestMount9PHandshakeSingleWriteAndForward(t *testing.T) {
	var gotReq mount9PRequest
	var gotID string
	var gotMSize int

	c := newMount9PConn(func(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
		gotReq, gotID, gotMSize = req, id, msize
		return newFake9PBackend(), nil
	}, 2*time.Second)
	defer c.Close()

	payload := []byte(`{"guest_path":"/workspace/dev1","uid":1000,"gid":1000,"read_only":true,"msize":65536}` + "\nhello")
	n, err := c.Write(payload)
	if err != nil {
		t.Fatalf("Write handshake: %v", err)
	}
	if n != len(payload) {
		t.Fatalf("Write n=%d, want %d", n, len(payload))
	}

	if gotID != "dev1" || gotMSize != 65536 || !gotReq.ReadOnly || gotReq.UID != 1000 || gotReq.GID != 1000 {
		t.Fatalf("unexpected mount args: req=%+v id=%q msize=%d", gotReq, gotID, gotMSize)
	}

	buf := make([]byte, 32)
	n, err = c.Read(buf)
	if err != nil {
		t.Fatalf("Read OK: %v", err)
	}
	if string(buf[:n]) != "OK\n" {
		t.Fatalf("got reply %q, want %q", buf[:n], "OK\n")
	}

	n, err = c.Read(buf)
	if err != nil {
		t.Fatalf("Read pipelined data: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("got pipelined data %q, want %q", buf[:n], "hello")
	}
}

func TestMount9PHandshakeFragmentedWrites(t *testing.T) {
	c := newMount9PConn(func(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
		return newFake9PBackend(), nil
	}, 2*time.Second)
	defer c.Close()

	line := `{"guest_path":"/workspace/dev","uid":1000,"gid":1000}` + "\r\n"
	for i := 0; i < len(line); i++ {
		if _, err := c.Write([]byte{line[i]}); err != nil {
			t.Fatalf("byte %d write failed: %v", i, err)
		}
	}

	buf := make([]byte, 16)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("Read OK: %v", err)
	}
	if string(buf[:n]) != "OK\n" {
		t.Fatalf("got %q, want OK\\n", buf[:n])
	}
}

func TestMount9PHandshakeErrors(t *testing.T) {
	t.Run("oversized line", func(t *testing.T) {
		c := newMount9PConn(func(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
			t.Fatal("mounter should not be called")
			return nil, nil
		}, 2*time.Second)
		defer c.Close()

		big := bytes.Repeat([]byte("a"), mount9PMaxHandshakeBytes+1)
		if _, err := c.Write(big); !errors.Is(err, errMount9PHandshakeTooLong) {
			t.Fatalf("got err=%v, want %v", err, errMount9PHandshakeTooLong)
		}
		buf := make([]byte, 128)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("Read ERR reply: %v", err)
		}
		if !strings.HasPrefix(string(buf[:n]), "ERR ") || !strings.HasSuffix(string(buf[:n]), "\n") {
			t.Fatalf("unexpected reply %q", buf[:n])
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		c := newMount9PConn(func(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
			t.Fatal("mounter should not be called")
			return nil, nil
		}, 2*time.Second)
		defer c.Close()

		if _, err := c.Write([]byte("{not-json\n")); err == nil {
			t.Fatal("expected error for invalid json")
		}
		buf := make([]byte, 128)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("Read ERR reply: %v", err)
		}
		if !strings.HasPrefix(string(buf[:n]), "ERR ") {
			t.Fatalf("unexpected reply %q", buf[:n])
		}
	})

	t.Run("mount failure returns ERR line", func(t *testing.T) {
		wantErr := errors.New("mount failed\nline2")
		c := newMount9PConn(func(req mount9PRequest, id string, msize int) (mount9PBackend, error) {
			return nil, wantErr
		}, 2*time.Second)
		defer c.Close()

		if _, err := c.Write([]byte(`{"guest_path":"/workspace/dev","uid":1000,"gid":1000}` + "\n")); !errors.Is(err, wantErr) {
			t.Fatalf("got err=%v, want %v", err, wantErr)
		}
		buf := make([]byte, 128)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("Read ERR reply: %v", err)
		}
		if string(buf[:n]) != "ERR mount failed line2\n" {
			t.Fatalf("unexpected reply %q", buf[:n])
		}
	})
}
