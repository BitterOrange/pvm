package tunnel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
)

var _ conn.Bind = (*ClientUDPBind)(nil)

// ClientUDPBind implements conn.Bind using per-peer connected outbound UDP
// sockets instead of wildcard listening sockets (0.0.0.0:0 or [::]:0).
type ClientUDPBind struct {
	mu      sync.Mutex
	conns   map[netip.AddrPort]*net.UDPConn
	dialing map[netip.AddrPort]*sync.Mutex
	opened  bool
	closed  bool
	fwmark  uint32

	dataPool  sync.Pool
	recvChan  chan *recvData
	closeChan chan struct{}
}

func NewClientUDPBind() conn.Bind {
	return &ClientUDPBind{
		dataPool: sync.Pool{
			New: func() any {
				return &recvData{buff: make([]byte, MaxSegmentSize)}
			},
		},
	}
}

func (b *ClientUDPBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opened {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	if port != 0 {
		return nil, 0, fmt.Errorf("client udp bind cannot listen on port %d", port)
	}
	b.conns = make(map[netip.AddrPort]*net.UDPConn)
	b.dialing = make(map[netip.AddrPort]*sync.Mutex)
	b.recvChan = make(chan *recvData, 1024)
	b.closeChan = make(chan struct{})
	b.opened = true
	b.closed = false
	closeChan, recvChan := b.closeChan, b.recvChan
	return []conn.ReceiveFunc{b.makeReceive(closeChan, recvChan)}, 0, nil
}

func (b *ClientUDPBind) makeReceive(closeChan <-chan struct{}, recvChan <-chan *recvData) conn.ReceiveFunc {
	return func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		select {
		case <-closeChan:
			return 0, net.ErrClosed
		case data, ok := <-recvChan:
			if !ok {
				return 0, net.ErrClosed
			}
			select {
			case <-closeChan:
				b.dataPool.Put(data)
				return 0, net.ErrClosed
			default:
			}
			n := copy(packets[0], data.buff[:data.size])
			sizes[0] = n
			eps[0] = data.endpoint
			b.dataPool.Put(data)
			return 1, nil
		}
	}
}

func (b *ClientUDPBind) Close() error {
	b.mu.Lock()
	if b.closed && !b.opened {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.opened = false
	conns := make([]*net.UDPConn, 0, len(b.conns))
	for _, c := range b.conns {
		conns = append(conns, c)
	}
	b.conns = nil
	b.dialing = nil
	closeChan := b.closeChan
	b.closeChan = nil
	b.mu.Unlock()

	var err error
	for _, c := range conns {
		if cerr := c.Close(); cerr != nil && !errors.Is(cerr, net.ErrClosed) && err == nil {
			err = cerr
		}
	}
	if closeChan != nil {
		close(closeChan)
	}
	return err
}

func (b *ClientUDPBind) dialLock(ap netip.AddrPort) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dialing == nil {
		b.dialing = make(map[netip.AddrPort]*sync.Mutex)
	}
	lock := b.dialing[ap]
	if lock == nil {
		lock = &sync.Mutex{}
		b.dialing[ap] = lock
	}
	return lock
}

func (b *ClientUDPBind) getConn(ap netip.AddrPort) (*net.UDPConn, error) {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	if !ap.IsValid() || ap.Port() == 0 {
		return nil, conn.ErrWrongEndpointType
	}
	b.mu.Lock()
	if b.closed || !b.opened {
		b.mu.Unlock()
		return nil, net.ErrClosed
	}
	if c := b.conns[ap]; c != nil {
		b.mu.Unlock()
		return c, nil
	}
	generation := b.closeChan
	recvChan := b.recvChan
	b.mu.Unlock()

	lock := b.dialLock(ap)
	lock.Lock()
	defer func() {
		lock.Unlock()
		b.mu.Lock()
		if b.dialing != nil && b.dialing[ap] == lock {
			delete(b.dialing, ap)
		}
		b.mu.Unlock()
	}()

	b.mu.Lock()
	if b.closed || !b.opened || b.closeChan != generation {
		b.mu.Unlock()
		return nil, net.ErrClosed
	}
	if c := b.conns[ap]; c != nil {
		b.mu.Unlock()
		return c, nil
	}
	b.mu.Unlock()

	network := "udp4"
	if ap.Addr().Is6() {
		network = "udp6"
	}
	raddr := &net.UDPAddr{
		IP:   ap.Addr().AsSlice(),
		Port: int(ap.Port()),
	}
	uconn, err := net.DialUDP(network, nil, raddr)
	if err != nil {
		return nil, err
	}
	disableUDPConnReset(uconn)

	b.mu.Lock()
	if b.closed || !b.opened || b.closeChan != generation {
		b.mu.Unlock()
		_ = uconn.Close()
		return nil, net.ErrClosed
	}
	if old := b.conns[ap]; old != nil && old != uconn {
		_ = old.Close()
	}
	b.conns[ap] = uconn
	b.mu.Unlock()

	go b.readConn(ap, uconn, generation, recvChan)
	return uconn, nil
}

func (b *ClientUDPBind) readConn(ap netip.AddrPort, uconn *net.UDPConn, closeChan <-chan struct{}, recvChan chan<- *recvData) {
	ep := &conn.StdNetEndpoint{AddrPort: ap}
	for {
		pkt := b.dataPool.Get().(*recvData)
		n, err := uconn.Read(pkt.buff[:])
		if err != nil {
			b.dataPool.Put(pkt)
			select {
			case <-closeChan:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Transient connected-UDP ICMP errors (e.g. ECONNREFUSED) should
			// not kill the receive loop while the peer is restarting.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		pkt.size = n
		pkt.endpoint = ep
		select {
		case <-closeChan:
			b.dataPool.Put(pkt)
			return
		case recvChan <- pkt:
		}
	}
}

func (b *ClientUDPBind) Send(bufs [][]byte, endpoint conn.Endpoint) error {
	var ap netip.AddrPort
	if sep, ok := endpoint.(*conn.StdNetEndpoint); ok {
		ap = sep.AddrPort
	} else {
		var err error
		ap, err = netip.ParseAddrPort(endpoint.DstToString())
		if err != nil {
			return conn.ErrWrongEndpointType
		}
	}
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	uconn, err := b.getConn(ap)
	if err != nil {
		return err
	}
	for _, buf := range bufs {
		if _, err := uconn.Write(buf); err != nil {
			if errors.Is(err, net.ErrClosed) {
				b.mu.Lock()
				if b.conns != nil && b.conns[ap] == uconn {
					delete(b.conns, ap)
				}
				b.mu.Unlock()
			}
			return err
		}
	}
	return nil
}

func (b *ClientUDPBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	e, err := netip.ParseAddrPort(s)
	if err != nil {
		return nil, err
	}
	return &conn.StdNetEndpoint{AddrPort: e}, nil
}

func (b *ClientUDPBind) BatchSize() int { return 1 }

func (b *ClientUDPBind) SetMark(mark uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fwmark = mark
	return nil
}
