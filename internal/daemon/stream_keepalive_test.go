package daemon

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/stream"
)

func TestStreamKeepaliveClosesUnresponsiveSession(t *testing.T) {
	prevInterval := streamKeepaliveInterval
	prevTimeout := streamKeepaliveTimeout
	streamKeepaliveInterval = 25 * time.Millisecond
	streamKeepaliveTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		streamKeepaliveInterval = prevInterval
		streamKeepaliveTimeout = prevTimeout
	})

	h, g := net.Pipe()
	defer g.Close()

	// Complete the initial handshake, then stop answering pings.
	go func() {
		buf := make([]byte, 9+8+8)
		if _, err := io.ReadFull(g, buf); err != nil {
			return
		}
		ack := make([]byte, len(buf))
		copy(ack, buf)
		ack[0] = 2 // frameHelloAck
		_, _ = g.Write(ack)
		_, _ = io.Copy(io.Discard, g)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sess, err := stream.Client(ctx, h)
	if err != nil {
		t.Fatalf("stream.Client: %v", err)
	}
	go streamKeepalive(sess)

	select {
	case <-sess.Done():
		if sess.Err() == nil {
			t.Fatal("expected non-nil error after keepalive timeout")
		}
	case <-time.After(2 * time.Second):
		sess.Close()
		t.Fatal("streamKeepalive did not close unresponsive session")
	}
}
