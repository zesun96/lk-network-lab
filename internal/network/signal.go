package network

import (
	"io"
	"net"
	"sync"
	"time"
)

// Gate is a loopback-only TCP path to the ephemeral lab signaling server.
// Closing both halves forces an actual WebSocket failure at partition time.
type Gate struct {
	ln      net.Listener
	dst     string
	mu      sync.Mutex
	clients map[net.Conn]bool
	blocked bool
}

func NewGate(dst string) (*Gate, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &Gate{ln: ln, dst: dst, clients: map[net.Conn]bool{}}
	go g.serve()
	return g, nil
}
func (g *Gate) URL() string { return "ws://" + g.ln.Addr().String() }
func (g *Gate) serve() {
	for {
		c, err := g.ln.Accept()
		if err != nil {
			return
		}
		g.mu.Lock()
		if g.blocked || len(g.clients) >= 24 {
			g.mu.Unlock()
			c.Close()
			continue
		}
		g.clients[c] = true
		g.mu.Unlock()
		go g.forward(c)
	}
}
func (g *Gate) forward(c net.Conn) {
	defer func() { c.Close(); g.mu.Lock(); delete(g.clients, c); g.mu.Unlock() }()
	dst, err := net.DialTimeout("tcp4", g.dst, 2*time.Second)
	if err != nil {
		return
	}
	defer dst.Close()
	go func() { io.Copy(c, dst); c.Close() }()
	io.Copy(dst, c)
}
func (g *Gate) Block(on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.blocked = on
	if on {
		for c := range g.clients {
			c.Close()
		}
	}
}
func (g *Gate) Close() { g.ln.Close(); g.Block(true) }
