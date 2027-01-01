package hostegress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServeConnectProxy(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	var (
		mu       sync.Mutex
		lastAddr string
	)
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		lastAddr = addr
		mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, echoLn.Addr().String())
	}

	proxyAddr, stop, err := ServeConnectProxy(context.Background(), dial)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// Non-CONNECT must be rejected with 405.
	resp, err := http.Get("http://" + proxyAddr + "/test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}

	// CONNECT tunnels both ways through dial.
	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusLine, "200 Connection Established") {
		t.Fatalf("CONNECT status = %q", statusLine)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	mu.Lock()
	gotAddr := lastAddr
	mu.Unlock()
	if gotAddr != "example.com:443" {
		t.Fatalf("dial addr = %q, want example.com:443", gotAddr)
	}

	payload := "hello-through-connect"
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatal(err)
	}
	if tc, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = tc.CloseWrite()
	}
	got, err := io.ReadAll(br)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("echoed = %q, want %q", got, payload)
	}

	// Calling stop twice is safe and closes the listener.
	stop()
	stop()
}
