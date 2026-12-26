package devicevpn

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClosedTunnel(t *testing.T) {
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ep := u.LocalAddr().(*net.UDPAddr).AddrPort().String()
	u.Close()
	packets := make(chan Packet, 20)
	tmp := t.TempDir()
	g, err := Start(t.Context(), tmp, ep, "127.0.0.0/24", func(p Packet) { packets <- p }, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	address := netip.MustParseAddrPort(ep)
	now := time.Now()
	if _, err = g.Provision("device-a", now.Unix()-1); err == nil {
		t.Fatal("expired device")
	}
	profile, err := g.Provision("device-a", now.Unix()+900)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(tmp, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Split(strings.Split(profile, "PrivateKey = ")[1], "\n")[0]
	if bytes.Contains(content, []byte(key)) {
		t.Fatal("private material persisted")
	}
	if _, err := ConnectProfile(strings.Replace(profile, "10.78.0.1/32", "0.0.0.0/0", 1), address); err == nil {
		t.Fatal("accepted a default route")
	}
	client, err := ConnectProfile(profile, address)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	dst := netip.AddrPortFrom(ServerIP, UDP)
	conn, err := client.Net.ListenUDPAddrPort(netip.AddrPortFrom(client.IP, 0))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	data := []byte{0x80, 0x61, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2}
	send := func(a netip.AddrPort) {
		t.Helper()
		if _, err := conn.WriteTo(data, net.UDPAddrFromAddrPort(a)); err != nil {
			t.Fatal(err)
		}
	}
	send(netip.AddrPortFrom(ServerIP, 22))
	send(netip.AddrPortFrom(serviceIP(3), UDP))
	send(dst)
	select {
	case p := <-packets:
		if p.User != "device-a" || !p.Media || !p.Up || p.TCP || p.Size != len(data)+28 {
			t.Fatal("wrong tunnel path")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("missing tunneled packet")
	}
	next, err := g.Provision("device-a", now.Unix()+900)
	if err != nil || next == profile {
		t.Fatal("renew failed")
	}
	send(dst)
	if err = g.Revoke("device-a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.Lease("device-a"); ok {
		t.Fatal("lease retained")
	}
	send(dst)
	select {
	case <-packets:
		t.Fatal("forbidden service or retired key accepted")
	case <-time.After(250 * time.Millisecond):
	}
}

func TestIPFilter(t *testing.T) {
	for _, b := range [][]byte{nil, make([]byte, 20), make([]byte, 100)} {
		if _, _, _, ok := parsePacket(b, true); ok {
			t.Fatal("invalid IPv4 accepted")
		}
	}
	b := make([]byte, 41)
	b[0] = 0x45
	b[3] = byte(len(b))
	b[9] = 6
	b[32] = 5 << 4
	copy(b[12:], serviceIP(3).AsSlice())
	copy(b[16:], ServerIP.AsSlice())
	b[20] = 0x90
	b[22] = byte(TCP >> 8)
	b[23] = byte(TCP & 255)
	if _, _, tcp, ok := parsePacket(b, true); !ok || !tcp {
		t.Fatal("media TCP rejected")
	}
	if _, _, _, ok := parsePacket(b, false); ok {
		t.Fatal("invalid direction")
	}
	b[6] = 0x20
	if _, _, _, ok := parsePacket(b, true); ok {
		t.Fatal("fragment accepted")
	}
}
