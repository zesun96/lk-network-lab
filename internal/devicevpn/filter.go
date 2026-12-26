package devicevpn

import (
	"encoding/binary"
	"io"
	"net/netip"
	"sync"

	"golang.zx2c4.com/wireguard/tun"
)

const (
	UDP = 17892
	TCP = 17891
	MTU = 1400
)

var ServerIP = netip.MustParseAddr("10.78.0.1")

type Packet struct {
	User           string
	Up, Media, TCP bool
	Size           int
	Deliver        func()
}

// The filter operates on the private, decrypted IP layer inside WireGuard.
// Routes are exact services. No forwarding between clients or to the LAN.
type filter struct {
	tun.Device
	gw     *Gateway
	queue  chan []byte
	done   chan struct{}
	mu     sync.RWMutex
	closed bool
}

func parsePacket(b []byte, up bool) (netip.Addr, bool, bool, bool) {
	if len(b) < 28 || b[0] != 0x45 || int(binary.BigEndian.Uint16(b[2:4])) != len(b) || binary.BigEndian.Uint16(b[6:8])&0x3fff != 0 {
		return netip.Addr{}, false, false, false
	}
	src := netip.AddrFrom4([4]byte(b[12:16]))
	dst := netip.AddrFrom4([4]byte(b[16:20]))
	a, bport := binary.BigEndian.Uint16(b[20:]), binary.BigEndian.Uint16(b[22:])
	if !up {
		src, dst = dst, src
		a, bport = bport, a
	}
	if dst != ServerIP || !src.Is4() || a == 0 {
		return netip.Addr{}, false, false, false
	}
	switch {
	case b[9] == 17 && bport == UDP && int(binary.BigEndian.Uint16(b[24:])) == len(b)-20:
		return src, len(b) >= 40 && b[28]>>6 == 2 && (b[29] < 192 || b[29] > 223), false, true
	case b[9] == 6 && bport == TCP && len(b) >= 40:
		header := 20 + int(b[32]>>4)*4
		if header < 40 || header > len(b) {
			return netip.Addr{}, false, false, false
		}
		return src, len(b)-header > 140, true, true
	}
	return netip.Addr{}, false, false, false
}

func (d *filter) schedule(b []byte, up bool) {
	ip, media, tcp, ok := parsePacket(b, up)
	if !ok {
		return
	}
	lease, ok := d.gw.owner(ip)
	if !ok {
		return
	}
	raw := append([]byte(nil), b...)
	d.gw.schedule(Packet{User: lease.User, Up: up, Media: media, TCP: tcp, Size: len(raw), Deliver: func() {
		now, ok := d.gw.owner(ip)
		if !ok || now.Public != lease.Public {
			return
		}
		if up {
			d.mu.RLock()
			if !d.closed {
				_, _ = d.Device.Write([][]byte{raw}, 0)
			}
			d.mu.RUnlock()
		} else {
			select {
			case d.queue <- raw:
			default:
			}
		}
	}})
}
func (d *filter) Write(buf [][]byte, offset int) (int, error) {
	for _, b := range buf {
		if len(b) > offset {
			d.schedule(b[offset:], true)
		}
	}
	return len(buf), nil
}
func (d *filter) pump() {
	buffers := [][]byte{make([]byte, 65535)}
	size := []int{0}
	for {
		n, err := d.Device.Read(buffers, size, 0)
		if err != nil {
			return
		}
		if n == 1 {
			d.schedule(buffers[0][:size[0]], false)
		}
	}
}
func (d *filter) Read(buf [][]byte, sizes []int, offset int) (int, error) {
	select {
	case b := <-d.queue:
		if len(buf[0])-offset < len(b) {
			return 0, io.ErrShortBuffer
		}
		sizes[0] = copy(buf[0][offset:], b)
		return 1, nil
	case <-d.done:
		return 0, io.EOF
	}
}
func (d *filter) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	close(d.done)
	return d.Device.Close()
}
