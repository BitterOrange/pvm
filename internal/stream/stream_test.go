package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// echoAddr is a loopback TCP echo server; real targets are TCP or unix
// sockets, which support half-close.
var echoAddr = func() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				io.Copy(c, c)
				c.(*net.TCPConn).CloseWrite()
			}()
		}
	}()
	return ln.Addr().String()
}()

// echoDial serves "echo" and refuses other targets.
func echoDial(target string) (io.ReadWriteCloser, error) {
	if target != "echo" {
		return nil, fmt.Errorf("target %q not allowed", target)
	}
	return net.Dial("tcp", echoAddr)
}

// pair connects a host session to a guest Serve over an in-memory pipe.
// junk is written to the guest first, as left over from an old session.
func pair(t *testing.T, junk []byte) *Session {
	t.Helper()
	h, g := net.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- Serve(g, echoDial)
	}()
	if len(junk) > 0 {
		// net.Pipe writes complete only once the guest has read them
		if _, err := h.Write(junk); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Client(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Error("guest session did not end after the host closed")
		}
	})
	return s
}

func TestEchoRoundTrip(t *testing.T) {
	s := pair(t, []byte("stale bytes PVMSTR without the full magic"))
	ctx := context.Background()
	st, err := s.Open(ctx, "echo")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		msg := []byte(fmt.Sprintf("message %d", i))
		if _, err := st.Write(msg); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(st, got); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("got %q, %v; want %q", got, err, msg)
		}
	}
	if _, err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	st.CloseWrite()
	if n, err := io.Copy(io.Discard, st); n != 0 || err != nil {
		t.Fatalf("after half-close: read %d, %v; want clean EOF", n, err)
	}
}

// More than the window must flow both ways at once without stalling.
func TestBulkConcurrentStreams(t *testing.T) {
	s := pair(t, nil)
	const size = 4 << 20
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := s.Open(context.Background(), "echo")
			if err != nil {
				errs <- err
				return
			}
			data := make([]byte, size)
			rand.Read(data)
			go func() {
				st.Write(data)
				st.CloseWrite()
			}()
			got, err := io.ReadAll(st)
			if err != nil || !bytes.Equal(got, data) {
				errs <- fmt.Errorf("echoed %d bytes, %v; want %d identical", len(got), err, size)
			}
			st.Close()
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("bulk transfer stalled")
	}
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestOpenRefusedTarget(t *testing.T) {
	s := pair(t, nil)
	if _, err := s.Open(context.Background(), "../../etc/passwd"); err == nil {
		t.Fatal("guest accepted a target outside its allowlist")
	}
	// the session survives a refused open
	if _, err := s.Open(context.Background(), "echo"); err != nil {
		t.Fatal(err)
	}
}

func TestGuestCannotOpen(t *testing.T) {
	h, g := net.Pipe()
	go func() {
		// guest side, played by hand: ack the hello, then try to open
		r := make([]byte, headerLen+len(magic)+8)
		io.ReadFull(g, r)
		ack := append(encodeHeader(frameHelloAck, 0, len(magic)+8), r[headerLen:]...)
		g.Write(ack)
		open := append(encodeHeader(frameOpen, 7, 4), "echo"...)
		g.Write(open)
		resp := make([]byte, headerLen)
		io.ReadFull(g, resp)
		if resp[0] != frameReset {
			t.Errorf("host answered a guest open with frame %d, want reset", resp[0])
		}
		g.Close()
	}()
	s, err := Client(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
}

func TestSessionCloseFailsStreams(t *testing.T) {
	s := pair(t, nil)
	st, err := s.Open(context.Background(), "echo")
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := st.Read(make([]byte, 1))
		read <- err
	}()
	s.Close()
	select {
	case err := <-read:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("read after session close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked after the session closed")
	}
}

func TestHandshakeTimeoutWithoutGuest(t *testing.T) {
	h, g := net.Pipe()
	go io.Copy(io.Discard, g)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if _, err := Client(ctx, h); err == nil {
		t.Fatal("handshake succeeded with no guest")
	}
}

type gatedWriter struct {
	mu      sync.Mutex
	order   []string
	sizes   []int
	started chan struct{}
	release chan struct{}
	blocked bool
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	block := !w.blocked && len(p) > headerLen
	if block {
		w.blocked = true
	}
	label := string(p[headerLen:])
	if len(label) > 4 {
		label = label[:4]
	}
	w.order = append(w.order, label)
	w.sizes = append(w.sizes, len(p))
	w.mu.Unlock()
	if block {
		close(w.started)
		<-w.release
	}
	return len(p), nil
}

func TestPriorityStreamPreemptsBulk(t *testing.T) {
	if !IsInteractiveTarget("tcp:22") {
		t.Fatal("expected tcp:22 to be interactive")
	}
	if IsInteractiveTarget("sshfs") {
		t.Fatal("expected sshfs not to be interactive")
	}

	// Deterministic write-gate preemption and bulk frame cap check.
	gw := &gatedWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	gs := newSession(nil, nil, true)
	gs.w = gw
	gs.c = io.NopCloser(bytes.NewReader(nil))

	bulkSt := newStream(gs, 1, "sshfs")
	bulkSt.SetPriority(false)
	if err := gs.register(bulkSt); err != nil {
		t.Fatal(err)
	}
	prioSt := newStream(gs, 2, "tcp:22")
	if err := gs.register(prioSt); err != nil {
		t.Fatal(err)
	}
	if !gs.HasPriorityStream() {
		t.Fatal("HasPriorityStream() = false; want true")
	}

	var gateWG sync.WaitGroup
	gateWG.Add(1)
	go func() {
		defer gateWG.Done()
		payload := bytes.Repeat([]byte("BULK"), MaxPayload/4)
		if _, err := bulkSt.Write(payload[:InteractiveBulkPayload+1024]); err != nil {
			t.Errorf("bulk Write: %v", err)
		}
	}()
	<-gw.started

	for i := range 4 {
		label := fmt.Sprintf("lo-%d", i)
		gateWG.Add(1)
		go func() {
			defer gateWG.Done()
			if err := gs.writeDataFrame(1, []byte(label), false); err != nil {
				t.Errorf("lo write: %v", err)
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)

	gateWG.Add(1)
	go func() {
		defer gateWG.Done()
		if err := gs.writeDataFrame(2, []byte("HIGH"), true); err != nil {
			t.Errorf("hi write: %v", err)
		}
	}()
	time.Sleep(25 * time.Millisecond)

	close(gw.release)
	gateWG.Wait()

	gw.mu.Lock()
	order := append([]string(nil), gw.order...)
	sizes := append([]int(nil), gw.sizes...)
	gw.mu.Unlock()

	if len(order) < 3 || order[0] != "BULK" || order[1] != "HIGH" {
		t.Fatalf("write order = %v; want [BULK HIGH ...]", order)
	}
	if sizes[0] != InteractiveBulkPayload+headerLen {
		t.Fatalf("first bulk frame size = %d; want %d", sizes[0], InteractiveBulkPayload+headerLen)
	}

	// End-to-end concurrent bulk + priority echo streams.
	s := pair(t, nil)
	const size = 2 << 20
	var wg sync.WaitGroup
	errs := make(chan error, 3)

	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := s.Open(context.Background(), "echo")
			if err != nil {
				errs <- err
				return
			}
			st.SetPriority(false)
			data := make([]byte, size)
			rand.Read(data)
			go func() {
				st.Write(data)
				st.CloseWrite()
			}()
			got, err := io.ReadAll(st)
			if err != nil || !bytes.Equal(got, data) {
				errs <- fmt.Errorf("bulk echoed %d bytes, %v; want %d identical", len(got), err, size)
			}
			st.Close()
		}()
	}

	prio, err := s.Open(context.Background(), "echo")
	if err != nil {
		t.Fatal(err)
	}
	prio.SetPriority(true)
	if !s.HasPriorityStream() {
		t.Fatal("HasPriorityStream() = false with priority stream open")
	}
	for i := range 50 {
		msg := []byte(fmt.Sprintf("interactive-%04d", i))
		if _, err := prio.Write(msg); err != nil {
			t.Fatalf("priority write %d: %v", i, err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(prio, got); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("priority echo %d: got %q, %v; want %q", i, got, err, msg)
		}
	}
	prio.CloseWrite()
	if n, err := io.Copy(io.Discard, prio); n != 0 || err != nil {
		t.Fatalf("priority after half-close: read %d, %v; want clean EOF", n, err)
	}
	prio.Close()

	// Wait briefly for peer close to be processed and stream removed if peer closed,
	// or remove via CloseWrite+peerDone.
	deadline := time.Now().Add(5 * time.Second)
	for s.HasPriorityStream() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.HasPriorityStream() {
		t.Fatal("HasPriorityStream() remained true after closing priority stream")
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("bulk transfer stalled")
	}
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

type countingWriter struct {
	w       io.Writer
	credits atomic.Int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	if len(p) >= headerLen && p[0] == frameCredit {
		cw.credits.Add(1)
	}
	return cw.w.Write(p)
}

func TestSmallRPCCreditThreshold(t *testing.T) {
	h, g := net.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- Serve(g, echoDial)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Client(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	cw := &countingWriter{w: s.w}
	s.w = cw
	t.Cleanup(func() {
		s.Close()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Error("guest session did not end after the host closed")
		}
	})

	st, err := s.Open(ctx, "echo")
	if err != nil {
		t.Fatal(err)
	}
	// 2,000 * 300 bytes = 600,000 bytes (~2.3x Window of 256 KiB).
	msg := bytes.Repeat([]byte("x"), 300)
	buf := make([]byte, len(msg))
	const rounds = 2000
	for i := range rounds {
		if _, err := st.Write(msg); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if _, err := io.ReadFull(st, buf); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	credits := cw.credits.Load()
	totalBytes := int64(rounds * len(msg))
	wantMax := totalBytes/(Window/4) + 2
	if credits == 0 || credits > wantMax {
		t.Fatalf("emitted %d frameCredit frames for %d bytes; want 1..%d", credits, totalBytes, wantMax)
	}
}
