// Command qa-probe connects an ephemeral browser test to a QA device network.
// The profile arrives on stdin. The local TURN credential is returned over an
// anonymous pipe and stays in the test processes until their stdin is closed.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"

	"github.com/pion/turn/v5"

	"lk-network-lab/internal/devicevpn"
)

type allocation struct{ c *devicevpn.TestClient }

var denied = errors.New("only QA media is permitted")

func (a allocation) Validate() error { return nil }
func (a allocation) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, denied
}
func (a allocation) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) { return nil, denied }
func (a allocation) AllocatePacketConn(c turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	if c.Network != "udp4" {
		return nil, nil, denied
	}
	socket, err := a.c.Net.ListenUDPAddrPort(netip.AddrPortFrom(a.c.IP, 0))
	if err != nil {
		return nil, nil, err
	}
	return onlyQA{socket}, socket.LocalAddr(), nil
}

type onlyQA struct{ net.PacketConn }

func (s onlyQA) WriteTo(b []byte, a net.Addr) (int, error) {
	if a.String() != netip.AddrPortFrom(devicevpn.ServerIP, devicevpn.UDP).String() {
		return 0, denied
	}
	return s.PacketConn.WriteTo(b, a)
}

func run() error {
	var input struct {
		Profile  string
		Endpoint netip.AddrPort
	}
	if json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&input) != nil {
		return denied
	}
	c, err := devicevpn.ConnectProfile(input.Profile, input.Endpoint)
	if err != nil {
		return err
	}
	defer c.Close()
	ln, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer ln.Close()
	var data [32]byte
	rand.Read(data[:])
	key := hex.EncodeToString(data[:])
	const realm = "test.local"
	cfg := turn.ServerConfig{Realm: realm, AuthHandler: func(a *turn.RequestAttributes) (string, []byte, bool) {
		if a.Username != "probe" || a.Realm != realm {
			return "", nil, false
		}
		return "probe", turn.GenerateAuthKey("probe", realm, key), true
	}, PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: ln, RelayAddressGenerator: allocation{c}, PermissionHandler: func(_ net.Addr, ip net.IP) bool { return ip.String() == devicevpn.ServerIP.String() }}}}
	server, err := turn.NewServer(cfg)
	if err != nil {
		return err
	}
	defer server.Close()
	if err = json.NewEncoder(os.Stdout).Encode(map[string]string{"urls": "turn:" + ln.LocalAddr().String() + "?transport=udp", "username": "probe", "credential": key}); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}
func main() {
	if run() != nil {
		os.Exit(1)
	}
}
