package devicevpn

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// TestClient is an in-memory device for opt-in acceptance checks. It only
// accepts the QA service route, never a default route or an arbitrary peer.
type TestClient struct {
	IP  netip.Addr
	Net *netstack.Net
	wg  *device.Device
}

func (c *TestClient) Close() { c.wg.Close() }

func ConnectProfile(profile string, expected netip.AddrPort) (*TestClient, error) {
	args := map[string]string{}
	for _, line := range strings.Split(profile, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			args[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	addr, err := netip.ParsePrefix(args["Address"])
	if err != nil || !addr.Addr().Is4() || addr.Bits() != 32 || addr.Addr().As4()[3] < 2 || addr.Addr().As4()[3] > 97 || addr.Addr() != serviceIP(addr.Addr().As4()[3]) ||
		args["AllowedIPs"] != ServerIP.String()+"/32" || args["Endpoint"] != expected.String() || !expected.Addr().Is4() || (!expected.Addr().IsPrivate() && !expected.Addr().IsLoopback()) || expected.Port() < 1024 {
		return nil, errors.New("unexpected test endpoint or device route")
	}
	private, err := wgtypes.ParseKey(args["PrivateKey"])
	if err != nil {
		return nil, errors.New("invalid profile key")
	}
	public, err := wgtypes.ParseKey(args["PublicKey"])
	if err != nil {
		return nil, errors.New("invalid gateway key")
	}
	socket, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(expected))
	if err != nil {
		return nil, err
	}
	source := socket.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	socket.Close()
	tun, tn, err := netstack.CreateNetTUN([]netip.Addr{addr.Addr()}, nil, MTU)
	if err != nil {
		return nil, err
	}
	wg := device.NewDevice(tun, &localBind{address: source, allowed: netip.PrefixFrom(expected.Addr(), 32)}, device.NewLogger(device.LogLevelSilent, ""))
	config := fmt.Sprintf("private_key=%x\npublic_key=%x\nendpoint=%s\nallowed_ip=%s/32\npersistent_keepalive_interval=15\n", private[:], public[:], expected, ServerIP)
	if wg.IpcSet(config) != nil || wg.Up() != nil {
		wg.Close()
		return nil, errors.New("test tunnel unavailable")
	}
	return &TestClient{IP: addr.Addr(), Net: tn, wg: wg}, nil
}
