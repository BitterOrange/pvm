package hostegress

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
)

// ServeConnectProxy listens on 127.0.0.1:0 and tunnels HTTP CONNECT requests
// through dial. Non-CONNECT requests are rejected with 405 Method Not Allowed.
// Calling stop closes the listener and any active tunnel connections.
func ServeConnectProxy(ctx context.Context, dial DialFunc) (addr string, stop func(), err error) {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	proxyCtx, cancel := context.WithCancel(ctx)
	var (
		mu       sync.Mutex
		conns    = make(map[net.Conn]struct{})
		stopOnce sync.Once
	)
	track := func(c net.Conn) {
		mu.Lock()
		conns[c] = struct{}{}
		mu.Unlock()
	}
	untrack := func(c net.Conn) {
		mu.Lock()
		delete(conns, c)
		mu.Unlock()
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodConnect {
				w.Header().Set("Allow", http.MethodConnect)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			host, port, err := net.SplitHostPort(req.Host)
			if err != nil || host == "" || port == "" {
				http.Error(w, "invalid CONNECT target", http.StatusBadRequest)
				return
			}
			up, err := dial(proxyCtx, "tcp", net.JoinHostPort(host, port))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = up.Close()
				http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, buf, err := hj.Hijack()
			if err != nil {
				_ = up.Close()
				return
			}
			track(clientConn)
			track(up)
			if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
				untrack(clientConn)
				untrack(up)
				_ = clientConn.Close()
				_ = up.Close()
				return
			}
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				if buf != nil && buf.Reader.Buffered() > 0 {
					_, _ = io.CopyN(up, buf.Reader, int64(buf.Reader.Buffered()))
				}
				_, _ = io.Copy(up, clientConn)
				if tc, ok := up.(interface{ CloseWrite() error }); ok {
					_ = tc.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				_, _ = io.Copy(clientConn, up)
				if tc, ok := clientConn.(interface{ CloseWrite() error }); ok {
					_ = tc.CloseWrite()
				}
			}()
			wg.Wait()
			untrack(clientConn)
			untrack(up)
			_ = clientConn.Close()
			_ = up.Close()
		}),
	}
	stop = func() {
		stopOnce.Do(func() {
			cancel()
			_ = srv.Close()
			mu.Lock()
			active := make([]net.Conn, 0, len(conns))
			for c := range conns {
				active = append(active, c)
			}
			conns = map[net.Conn]struct{}{}
			mu.Unlock()
			for _, c := range active {
				_ = c.Close()
			}
		})
	}
	go func() {
		select {
		case <-proxyCtx.Done():
			stop()
		}
	}()
	go func() {
		_ = srv.Serve(ln)
	}()
	return ln.Addr().String(), stop, nil
}
