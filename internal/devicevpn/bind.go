// Package devicevpn runs a closed WireGuard network for test media.
// Its in-process IP stack never changes host routes, DNS or interfaces.
package devicevpn

import (
	"errors"
	"net"
	"net/netip"
	"sync"

	"golang.zx2c4.com/wireguard/conn"
)

// Bind only the configured QA address. The default WireGuard bind also
// accepts packets on unrelated physical interfaces.
type localBind struct {
	mu      sync.Mutex
	address netip.Addr
	allowed netip.Prefix
	socket  *net.UDPConn
}

func (b *localBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.socket != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	udp, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(b.address, port)))
	if err != nil {
		return nil, 0, err
	}
	b.socket = udp
	receive := func(p [][]byte, sizes []int, ep []conn.Endpoint) (int, error) {
		for {
			n, from, err := udp.ReadFromUDPAddrPort(p[0])
			if err != nil {
				return 0, err
			}
			if n == 0 || !b.allowed.Contains(from.Addr()) {
				continue
			}
			sizes[0] = n
			ep[0] = &conn.StdNetEndpoint{AddrPort: from}
			return 1, nil
		}
	}
	return []conn.ReceiveFunc{receive}, uint16(udp.LocalAddr().(*net.UDPAddr).Port), nil
}
func (b *localBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.socket == nil {
		return nil
	}
	err := b.socket.Close()
	b.socket = nil
	return err
}
func (b *localBind) BatchSize() int { return 1 }
func (b *localBind) SetMark(mark uint32) error {
	if mark != 0 {
		return errors.New("packet marks disabled")
	}
	return nil
}
func (b *localBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	addr, err := netip.ParseAddrPort(s)
	if err != nil || !b.allowed.Contains(addr.Addr()) {
		return nil, errors.New("outside QA LAN")
	}
	return &conn.StdNetEndpoint{AddrPort: addr}, nil
}
func (b *localBind) Send(p [][]byte, ep conn.Endpoint) error {
	addr, ok := ep.(*conn.StdNetEndpoint)
	if !ok || !b.allowed.Contains(addr.Addr()) {
		return conn.ErrWrongEndpointType
	}
	b.mu.Lock()
	udp := b.socket
	b.mu.Unlock()
	if udp == nil {
		return net.ErrClosed
	}
	for _, frame := range p {
		if _, err := udp.WriteToUDPAddrPort(frame, addr.AddrPort); err != nil {
			return err
		}
	}
	return nil
}
