package runner

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"time"

	"github.com/livekit/protocol/auth"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/virtual"
)

// VirtualSFU keeps signaling on an ephemeral loopback socket. Only media
// from the dedicated virtual lab is advertised on the private LAN address.
func VirtualSFU(bin string) virtual.Launch {
	return func(host string, udp int, call string) (*virtual.SFU, error) {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || udp < 1024 || udp > 65535 {
			return nil, errors.New("invalid virtual SFU address")
		}
		port, _, err := sfuPorts()
		if err != nil {
			return nil, err
		}
		secret := nonce()
		node := &virtual.SFU{Origin: fmt.Sprintf("http://127.0.0.1:%d", port)}
		for i, id := range []string{"a", "b"} {
			token, e := auth.NewAccessToken(testKey, secret).SetIdentity("virtual-" + id).SetName("Virtual " + id).SetValidFor(virtual.Duration + time.Minute).SetVideoGrant(&auth.VideoGrant{RoomJoin: true, Room: "pve-" + call}).ToJWT()
			if e != nil {
				return nil, e
			}
			node.Tokens[i] = token
		}
		// Use the same authenticated ingest format as a regular lab run.
		// Only aggregate counts reach the virtual call page.
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		s := &session{peers: map[string]string{}, secret: nonce(), sfuKey: nonce(), url: "http://" + ln.Addr().String()}
		mux := http.NewServeMux()
		mux.Handle("POST /api/ingest", s)
		collector := &http.Server{Handler: mux, ReadTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 10 * time.Second}
		go collector.Serve(ln)
		config := fmt.Sprintf(`port: %d
bind_addresses: ["127.0.0.1"]
rtc:
  node_ip: %s
  use_external_ip: false
  udp_port: %d
  tcp_port: 0
  ips:
    includes: ["%s/32"]
  stun_servers: ["%s:%d"]
keys:
  %s: %s
logging:
  level: error
`, port, host, udp, host, host, udp, testKey, secret)
		cmd := exec.Command(bin)
		cmd.Env = envWithoutSecrets("LIVEKIT_CONFIG="+config, "OBSERVER_URL="+s.url, "OBSERVER_INGEST_KEY="+s.sfuKey)
		p, err := launch(cmd)
		if err != nil {
			collector.Close()
			return nil, errors.New("cannot launch virtual SFU")
		}
		node.Stop = func() { p.close(); collector.Close() }
		node.Done = p.done
		node.Rows = func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.rows) }
		node.Read = func(start int) []result.Row {
			s.mu.Lock()
			defer s.mu.Unlock()
			if start < 0 || start >= len(s.rows) {
				return nil
			}
			return append([]result.Row(nil), s.rows[start:]...)
		}
		timer := time.NewTimer(9 * time.Second)
		defer timer.Stop()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-timer.C:
				node.Stop()
				return nil, errors.New("virtual SFU did not start in time")
			case <-p.done:
				collector.Close()
				return nil, p.failure("virtual SFU exited")
			case <-ticker.C:
				conn, e := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
				if e == nil {
					conn.Close()
					return node, nil
				}
			}
		}
	}
}
