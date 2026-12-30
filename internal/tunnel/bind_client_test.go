package tunnel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

func TestClientTCPBindOpensNoListenerAndHandshakes(t *testing.T) {
	cb := NewClientTCPBind().(*TCPBind)
	if _, _, err := cb.Open(12345); err == nil {
		t.Fatal("client tcp bind must reject non-zero listen port")
	}
	fns, port, err := cb.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	if port != 0 || cb.listener != nil {
		t.Fatalf("client tcp bind opened listener: port=%d listener=%v", port, cb.listener)
	}
	if _, _, err := cb.Open(0); !errors.Is(err, conn.ErrBindAlreadyOpen) {
		t.Fatalf("second Open: %v", err)
	}
	if err := cb.Close(); err != nil {
		t.Fatal(err)
	}
	_ = fns

	sb := NewTCPBind().(*TCPBind)
	ta, tb := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
	da, err := NewDevice(ta.TUN(), NewClientTCPBind(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer da.Close()
	db, err := NewDevice(tb.TUN(), sb, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ka, _ := GenerateKey()
	kb, _ := GenerateKey()
	pa, _ := PublicKey(ka)
	pb, _ := PublicKey(kb)
	kha, _ := Hex(ka)
	khb, _ := Hex(kb)
	pha, _ := Hex(pa)
	phb, _ := Hex(pb)

	sb.mu.Lock()
	srvPort := sb.listener.Addr().(*net.TCPAddr).Port
	sb.mu.Unlock()

	if err := db.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=203.0.113.1/32\n", khb, pha)); err != nil {
		t.Fatal(err)
	}
	if err := da.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=203.0.113.2/32\n", kha, phb, srvPort)); err != nil {
		t.Fatal(err)
	}

	packet := tuntest.Ping(netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.1"))
	select {
	case ta.Outbound <- packet:
	case <-time.After(4 * time.Second):
		t.Fatal("TUN write timeout")
	}
	select {
	case <-tb.Inbound:
	case <-time.After(4 * time.Second):
		t.Fatal("client tcp bind did not deliver authenticated ping")
	}
}

func TestClientUDPBindConnectedOnlyAndHandshakes(t *testing.T) {
	ub := NewClientUDPBind().(*ClientUDPBind)
	if _, _, err := ub.Open(12345); err == nil {
		t.Fatal("client udp bind must reject non-zero listen port")
	}
	old, port, err := ub.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	if port != 0 {
		t.Fatalf("client udp bind returned non-zero listen port %d", port)
	}
	if _, _, err := ub.Open(0); !errors.Is(err, conn.ErrBindAlreadyOpen) {
		t.Fatalf("second Open: %v", err)
	}
	if err := ub.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ub.Open(0); err != nil {
		t.Fatal(err)
	}
	// Generation isolation: old receiver must not consume new generation's packet.
	data := ub.dataPool.Get().(*recvData)
	data.size = 1
	data.buff[0] = 7
	ub.recvChan <- data
	if n, rerr := old[0]([][]byte{make([]byte, MaxSegmentSize)}, make([]int, 1), make([]conn.Endpoint, 1)); n != 0 || !errors.Is(rerr, net.ErrClosed) {
		t.Fatalf("old receiver consumed new generation: n=%d err=%v", n, rerr)
	}
	ub.Close()

	// Full WireGuard handshake + ping against standard UDP server bind.
	ta, tb := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
	da, err := NewDevice(ta.TUN(), NewClientUDPBind(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer da.Close()
	db, err := NewDevice(tb.TUN(), conn.NewStdNetBind(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ka, _ := GenerateKey()
	kb, _ := GenerateKey()
	pa, _ := PublicKey(ka)
	pb, _ := PublicKey(kb)
	kha, _ := Hex(ka)
	khb, _ := Hex(kb)
	pha, _ := Hex(pa)
	phb, _ := Hex(pb)

	probe, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvPort := probe.LocalAddr().(*net.UDPAddr).Port
	probe.Close()

	if err := db.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=%d\npublic_key=%s\nallowed_ip=203.0.113.1/32\n", khb, srvPort, pha)); err != nil {
		t.Fatal(err)
	}
	if err := da.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=203.0.113.2/32\n", kha, phb, srvPort)); err != nil {
		t.Fatal(err)
	}

	packet := tuntest.Ping(netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.1"))
	select {
	case ta.Outbound <- packet:
	case <-time.After(4 * time.Second):
		t.Fatal("TUN write timeout")
	}
	select {
	case <-tb.Inbound:
	case <-time.After(4 * time.Second):
		t.Fatal("client udp bind did not deliver authenticated ping")
	}
}
