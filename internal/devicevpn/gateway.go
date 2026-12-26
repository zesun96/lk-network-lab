package devicevpn

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

type Lease struct {
	User    string     `json:"user"`
	Address netip.Addr `json:"address"`
	Public  string     `json:"publicKey"`
	Expires int64      `json:"expires"`
}

type Gateway struct {
	ops      sync.Mutex
	mu       sync.RWMutex
	peers    map[netip.Addr]Lease
	flows    map[string]*flow
	private  wgtypes.Key
	addr     netip.AddrPort
	state    string
	wg       *device.Device
	udp      net.PacketConn
	tcp      net.Listener
	closed   bool
	schedule func(Packet)
}

func serviceIP(slot byte) netip.Addr { return netip.AddrFrom4([4]byte{10, 78, 0, slot}) }
func Start(ctx context.Context, state, listen, subnet string, schedule func(Packet), allowed func(string) bool) (*Gateway, error) {
	addr, err := netip.ParseAddrPort(listen)
	prefix, e := netip.ParsePrefix(subnet)
	if err != nil || e != nil || !addr.Addr().Is4() || addr.Port() < 1024 || !addr.Addr().IsPrivate() && !addr.Addr().IsLoopback() || !prefix.Contains(addr.Addr()) || prefix.Contains(ServerIP) || prefix.Bits() < 16 || schedule == nil || allowed == nil {
		return nil, errors.New("VPN requires an explicit private QA LAN, a distinct virtual subnet and a high UDP port")
	}
	g := &Gateway{peers: map[netip.Addr]Lease{}, flows: map[string]*flow{}, addr: addr, state: state, schedule: schedule}
	if err = g.load(allowed); err != nil {
		return nil, err
	}
	tun, stack, err := netstack.CreateNetTUN([]netip.Addr{ServerIP}, nil, MTU)
	if err != nil {
		return nil, err
	}
	d := &filter{Device: tun, gw: g, done: make(chan struct{}), queue: make(chan []byte, 2048)}
	go d.pump()
	g.wg = device.NewDevice(d, &localBind{address: addr.Addr(), allowed: prefix}, device.NewLogger(device.LogLevelSilent, ""))
	success := false
	defer func() {
		if !success {
			g.Close()
		}
	}()
	conf := fmt.Sprintf("private_key=%x\nlisten_port=%d\n", g.private[:], addr.Port())
	for _, lease := range g.peers {
		conf += setPeer(lease)
	}
	if g.wg.IpcSet(conf) != nil {
		return nil, errors.New("WireGuard configuration rejected")
	}
	if err = g.wg.Up(); err != nil {
		return nil, err
	}
	udp, err := stack.ListenUDPAddrPort(netip.AddrPortFrom(ServerIP, UDP))
	if err != nil {
		return nil, err
	}
	g.udp = udp
	tcp, err := stack.ListenTCPAddrPort(netip.AddrPortFrom(ServerIP, TCP))
	if err != nil {
		return nil, err
	}
	g.tcp = tcp
	go g.serveUDP()
	go g.serveTCP()
	success = true
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				g.Close()
				return
			case now := <-tick.C:
				if !g.expire(now, allowed) {
					return
				}
			}
		}
	}()
	return g, nil
}
func (g *Gateway) Close() {
	g.ops.Lock()
	defer g.ops.Unlock()
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.closed = true
	var old []*flow
	for _, f := range g.flows {
		old = append(old, f)
	}
	clear(g.flows)
	g.mu.Unlock()
	if g.tcp != nil {
		g.tcp.Close()
	}
	if g.udp != nil {
		g.udp.Close()
	}
	for _, f := range old {
		f.close()
	}
	if g.wg != nil {
		g.wg.Close()
	}
}
func (g *Gateway) owner(ip netip.Addr) (Lease, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	l, ok := g.peers[ip]
	return l, ok && !g.closed && l.Expires > time.Now().Unix()
}

func (g *Gateway) load(allowed func(string) bool) error {
	if err := os.MkdirAll(g.state, 0700); err != nil {
		return err
	}
	keyfile := filepath.Join(g.state, "server.key")
	b, err := os.ReadFile(keyfile)
	if os.IsNotExist(err) {
		key, e := wgtypes.GeneratePrivateKey()
		if e != nil {
			return e
		}
		if err = os.WriteFile(keyfile, []byte(key.String()), 0600); err != nil {
			return err
		}
		g.private = key
	} else if err != nil {
		return err
	} else {
		k, e := wgtypes.ParseKey(string(b))
		if e != nil {
			return errors.New("invalid gateway key")
		}
		g.private = k
	}
	b, err = os.ReadFile(filepath.Join(g.state, "leases.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var leases []Lease
	if err = json.Unmarshal(b, &leases); err != nil {
		return err
	}
	for _, l := range leases {
		if l.Expires <= time.Now().Unix() || !allowed(l.User) {
			continue
		}
		key, err := hex.DecodeString(l.Public)
		if err != nil || len(key) != 32 || !l.Address.Is4() || l.Address != serviceIP(l.Address.As4()[3]) || l.Address.As4()[3] < 2 || l.Address.As4()[3] > 97 {
			return errors.New("invalid WireGuard lease")
		}
		g.peers[l.Address] = l
	}
	return nil
}

func (g *Gateway) saveLocked() error {
	list := make([]Lease, 0, len(g.peers))
	for _, l := range g.peers {
		list = append(list, l)
	}
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	dst := filepath.Join(g.state, "leases.json")
	if err = os.WriteFile(dst+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(dst+".new", dst)
}
func setPeer(l Lease) string {
	return "public_key=" + l.Public + "\nreplace_allowed_ips=true\nallowed_ip=" + l.Address.String() + "/32\n"
}
func delPeer(l Lease) string { return "public_key=" + l.Public + "\nremove=true\n" }

func (g *Gateway) Lease(user string) (Lease, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, l := range g.peers {
		if l.User == user && !g.closed && l.Expires > time.Now().Unix() {
			return l, true
		}
	}
	return Lease{}, false
}

// Provision returns a device private key only to its owner, exactly once.
// Only its public key and the address lease survive the request.
func (g *Gateway) Provision(user string, expiry int64) (string, error) {
	g.ops.Lock()
	defer g.ops.Unlock()
	if user == "" || expiry <= time.Now().Unix() || expiry > time.Now().Unix()+86400 {
		return "", errors.New("invalid tunnel lifetime")
	}
	if err := g.revoke(user); err != nil {
		return "", err
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return "", err
	}
	pub := key.PublicKey()
	l := Lease{User: user, Public: hex.EncodeToString(pub[:]), Expires: expiry}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return "", net.ErrClosed
	}
	for i := byte(2); i < 98; i++ {
		ip := serviceIP(i)
		if _, ok := g.peers[ip]; !ok {
			l.Address = ip
			break
		}
	}
	g.mu.Unlock()
	if !l.Address.IsValid() {
		return "", errors.New("gateway capacity reached")
	}
	if g.wg.IpcSet(setPeer(l)) != nil {
		return "", errors.New("could not provision device")
	}
	g.mu.Lock()
	g.peers[l.Address] = l
	err = g.saveLocked()
	if err != nil {
		delete(g.peers, l.Address)
	}
	g.mu.Unlock()
	if err != nil {
		_ = g.wg.IpcSet(delPeer(l))
		return "", err
	}
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s/32
MTU = %d

[Peer]
PublicKey = %s
AllowedIPs = %s/32
Endpoint = %s
PersistentKeepalive = 15
`, key.String(), l.Address, MTU, g.private.PublicKey().String(), ServerIP, g.addr), nil
}
func (g *Gateway) Revoke(user string) error {
	g.ops.Lock()
	defer g.ops.Unlock()
	return g.revoke(user)
}
func (g *Gateway) revoke(user string) error {
	g.mu.Lock()
	var found Lease
	for ip, l := range g.peers {
		if l.User == user {
			delete(g.peers, ip)
			found = l
			break
		}
	}
	if !found.Address.IsValid() {
		g.mu.Unlock()
		return nil
	}
	err := g.saveLocked()
	g.mu.Unlock()
	g.Disconnect(user)
	if g.wg.IpcSet(delPeer(found)) != nil {
		return errors.New("failed to remove device key")
	}
	return err
}
func (g *Gateway) expire(now time.Time, allowed func(string) bool) bool {
	g.mu.RLock()
	if g.closed {
		g.mu.RUnlock()
		return false
	}
	ls := make([]Lease, 0, len(g.peers))
	for _, l := range g.peers {
		ls = append(ls, l)
	}
	var stale []*flow
	for _, f := range g.flows {
		if now.Unix()-f.last.Load() > 90 {
			stale = append(stale, f)
		}
	}
	g.mu.RUnlock()
	for _, f := range stale {
		g.closeFlow(f)
	}
	for _, l := range ls {
		if now.Unix() >= l.Expires || !allowed(l.User) {
			g.ops.Lock()
			g.mu.RLock()
			current := g.peers[l.Address]
			g.mu.RUnlock()
			if current.Public == l.Public {
				_ = g.revoke(l.User)
			}
			g.ops.Unlock()
		}
	}
	return true
}
