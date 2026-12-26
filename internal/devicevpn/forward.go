package devicevpn

import (
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Two fixed loopback sockets terminate test media. The gateway does not
// implement general-purpose forwarding, DNS or default routes.
type flow struct {
	remote net.Conn
	client net.Conn
	key    string
	user   string
	once   sync.Once
	last   atomic.Int64
}

func (f *flow) touch() { f.last.Store(time.Now().Unix()) }
func (f *flow) close() {
	f.once.Do(func() {
		_ = f.remote.Close()
		if f.client != nil {
			_ = f.client.Close()
		}
	})
}
func (g *Gateway) Disconnect(user string) int {
	g.mu.Lock()
	var old []*flow
	for k, f := range g.flows {
		if f.user == user {
			old = append(old, f)
			delete(g.flows, k)
		}
	}
	g.mu.Unlock()
	for _, f := range old {
		f.close()
	}
	return len(old)
}
func (g *Gateway) closeFlow(f *flow) {
	g.mu.Lock()
	if g.flows[f.key] == f {
		delete(g.flows, f.key)
	}
	g.mu.Unlock()
	f.close()
}
func (g *Gateway) allocate(addr net.Addr, client net.Conn) (*flow, bool) {
	source, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return nil, false
	}
	proto, port := "udp4", "17892"
	if client != nil {
		proto, port = "tcp4", "17891"
	}
	key := proto + "/" + source.String()
	g.mu.Lock()
	defer g.mu.Unlock()
	l, ok := g.peers[source.Addr().Unmap()]
	if !ok || g.closed || l.Expires <= time.Now().Unix() {
		return nil, false
	}
	if f, ok := g.flows[key]; ok {
		if client != nil || f.user != l.User {
			return nil, false
		}
		f.touch()
		return f, false
	}
	n := 0
	for _, other := range g.flows {
		if other.user == l.User {
			n++
		}
	}
	if n >= 16 {
		return nil, false
	}
	s, err := net.DialTimeout(proto, "127.0.0.1:"+port, 500*time.Millisecond)
	if err != nil {
		return nil, false
	}
	f := &flow{remote: s, client: client, user: l.User, key: key}
	f.touch()
	g.flows[key] = f
	return f, true
}
func (g *Gateway) serveUDP() {
	b := make([]byte, 65535)
	for {
		n, a, err := g.udp.ReadFrom(b)
		if err != nil {
			return
		}
		f, fresh := g.allocate(a, nil)
		if f == nil {
			continue
		}
		if fresh {
			go g.downlink(f, a)
		}
		if _, err := f.remote.Write(b[:n]); err != nil {
			g.closeFlow(f)
		}
	}
}
func (g *Gateway) downlink(f *flow, a net.Addr) {
	defer g.closeFlow(f)
	b := make([]byte, 65535)
	for {
		n, err := f.remote.Read(b)
		if err != nil {
			return
		}
		f.touch()
		if _, err := g.udp.WriteTo(b[:n], a); err != nil {
			return
		}
	}
}

type activityWriter struct {
	io.Writer
	flow *flow
}

func (w activityWriter) Write(p []byte) (int, error) { w.flow.touch(); return w.Writer.Write(p) }
func (g *Gateway) serveTCP() {
	for {
		c, err := g.tcp.Accept()
		if err != nil {
			return
		}
		f, ok := g.allocate(c.RemoteAddr(), c)
		if !ok {
			c.Close()
			continue
		}
		go func() { defer g.closeFlow(f); _, _ = io.Copy(activityWriter{f.remote, f}, c) }()
		go func() { defer g.closeFlow(f); _, _ = io.Copy(activityWriter{c, f}, f.remote) }()
	}
}
