package receiver

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

type datagram struct {
	data []byte
	addr net.Addr
}

// peerConn 讓每支手機的 ICE agent 以為自己獨占一個 socket，實際上共用同一個 UDP port。
// 它同時實作 ice.UDPMux：分流已經由 Receiver 依來源位址做完，這裡永遠只有一條連線。
type peerConn struct {
	parent  *net.UDPConn
	local   *net.UDPAddr
	packets chan datagram
	done    chan struct{}
	once    sync.Once
}

func newPeerConn(parent *net.UDPConn) *peerConn {
	local := *parent.LocalAddr().(*net.UDPAddr)
	if local.IP.IsUnspecified() {
		local.IP = net.IPv4(127, 0, 0, 1) // 只是 ICE 內部的標籤，手機看的是 QR code 裡的位址
	}
	return &peerConn{parent: parent, local: &local, packets: make(chan datagram, 256), done: make(chan struct{})}
}

func (c *peerConn) deliver(b []byte, from netip.AddrPort) {
	select {
	case c.packets <- datagram{append([]byte(nil), b...), net.UDPAddrFromAddrPort(from)}:
	default: // 塞住就丟，跟真的 UDP 一樣
	}
}

func (c *peerConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case p := <-c.packets:
		return copy(b, p.data), p.addr, nil
	case <-c.done:
		return 0, nil, net.ErrClosed
	}
}

func (c *peerConn) WriteTo(b []byte, a net.Addr) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
		return c.parent.WriteTo(b, a)
	}
}

func (c *peerConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func (c *peerConn) LocalAddr() net.Addr { return c.local }

// SetDeadline 只有 pion 關閉 candidate 時會用到，用意是讓卡住的讀取立刻返回。
func (c *peerConn) SetDeadline(t time.Time) error {
	if !t.IsZero() && !t.After(time.Now()) {
		return c.Close()
	}
	return nil
}
func (c *peerConn) SetReadDeadline(t time.Time) error { return c.SetDeadline(t) }
func (c *peerConn) SetWriteDeadline(time.Time) error  { return nil }

func (c *peerConn) GetConn(string, net.Addr) (net.PacketConn, error) { return c, nil }
func (c *peerConn) RemoveConnByUfrag(string)                         {}
func (c *peerConn) GetListenAddresses() []net.Addr                   { return []net.Addr{c.local} }
