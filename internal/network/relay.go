package network

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/pion/turn/v5"
	"lk-network-lab/internal/scenario"
)

var loopback = net.IPv4(127, 0, 0, 1)
var errTransport = errors.New("only the local SFU UDP endpoint is permitted")

type Relay struct {
	fabric  *Fabric
	sfu     *net.UDPAddr
	server  *turn.Server
	url     string
	users   map[string]string
	mu      sync.Mutex
	closed  bool
	sockets map[*socket]bool
}

func NewRelay(p scenario.Plan, f *Fabric, sfuPort int) (*Relay, error) {
	ln, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
	if err != nil {
		return nil, err
	}
	r := &Relay{fabric: f, sfu: &net.UDPAddr{IP: loopback, Port: sfuPort}, url: "turn:" + ln.LocalAddr().String() + "?transport=udp", users: map[string]string{}, sockets: map[*socket]bool{}}
	for _, c := range p.Peers {
		var secret [24]byte
		rand.Read(secret[:])
		r.users[c.ID] = hex.EncodeToString(secret[:])
	}
	r.server, err = turn.NewServer(turn.ServerConfig{
		Realm: "lab.local",
		AuthHandler: func(a *turn.RequestAttributes) (string, []byte, bool) {
			password, ok := r.users[a.Username]
			if !ok || a.Realm != "lab.local" {
				return "", nil, false
			}
			return a.Username, turn.GenerateAuthKey(a.Username, a.Realm, password), true
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: ln, RelayAddressGenerator: r,
			PermissionHandler: func(_ net.Addr, ip net.IP) bool { return ip.Equal(loopback) },
		}},
	})
	if err != nil {
		ln.Close()
		return nil, err
	}
	return r, nil
}
func (r *Relay) ICE(peer string) map[string]string {
	return map[string]string{"urls": r.url, "username": peer, "credential": r.users[peer]}
}

func (r *Relay) Validate() error {
	if r.sfu.Port < 1 || r.sfu.Port > 65535 {
		return errTransport
	}
	return nil
}
func (r *Relay) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, errTransport
}
func (r *Relay) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) { return nil, errTransport }
func (r *Relay) AllocatePacketConn(c turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || c.Network != "udp4" || r.users[c.UserID] == "" || len(r.sockets) >= 64 {
		return nil, nil, errTransport
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
	if err != nil {
		return nil, nil, err
	}
	s := &socket{UDPConn: conn, relay: r, peer: c.UserID, rx: make(chan []byte, 512), done: make(chan struct{}), current: conn}
	r.sockets[s] = true
	go s.receive(conn)
	return s, conn.LocalAddr(), nil
}

// Rebind changes the source UDP port seen by the SFU without forwarding any
// packet outside loopback. The existing ICE allocation must recover on its own.
func (r *Relay) Rebind(peer string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := 0
	for s := range r.sockets {
		if s.peer != peer {
			continue
		}
		next, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
		if err != nil {
			return changed, err
		}
		old := s.current
		s.current = next
		old.Close()
		go s.receive(next)
		changed++
	}
	if changed == 0 {
		return 0, fmt.Errorf("no active relay allocation for %s", peer)
	}
	return changed, nil
}
func (r *Relay) Close() {
	r.mu.Lock()
	r.closed = true
	for s := range r.sockets {
		s.stop()
	}
	r.mu.Unlock()
	r.server.Close()
}

// UDPConn supplies the original TURN allocation address. The active outward
// socket may change. Only encrypted datagrams are queued, never packet logs.
type socket struct {
	*net.UDPConn
	relay   *Relay
	peer    string
	rx      chan []byte
	done    chan struct{}
	current *net.UDPConn
}

func (s *socket) allowed(addr net.Addr) bool {
	a, ok := addr.(*net.UDPAddr)
	return ok && a.Port == s.relay.sfu.Port && a.IP.Equal(s.relay.sfu.IP)
}
func (s *socket) receive(conn *net.UDPConn) {
	buf := make([]byte, 65536)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if !s.allowed(addr) {
			continue
		}
		b := append([]byte(nil), buf[:n]...)
		s.relay.fabric.Send(s.peer, "down", n, func() {
			select {
			case s.rx <- b:
			default:
			}
		})
	}
}
func (s *socket) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case b := <-s.rx:
		return copy(p, b), s.relay.sfu, nil
	case <-s.done:
		return 0, nil, net.ErrClosed
	}
}
func (s *socket) WriteTo(p []byte, a net.Addr) (int, error) {
	if !s.allowed(a) {
		return 0, errTransport
	}
	s.relay.mu.Lock()
	conn := s.current
	s.relay.mu.Unlock()
	if conn == nil {
		return 0, net.ErrClosed
	}
	b := append([]byte(nil), p...)
	s.relay.fabric.Send(s.peer, "up", len(b), func() { conn.WriteToUDP(b, s.relay.sfu) })
	return len(p), nil
}
func (s *socket) stop() {
	if s.current == nil {
		return
	}
	delete(s.relay.sockets, s)
	close(s.done)
	s.current.Close()
	s.current = nil
}
func (s *socket) Close() error {
	s.relay.mu.Lock()
	defer s.relay.mu.Unlock()
	s.stop()
	return nil
}
