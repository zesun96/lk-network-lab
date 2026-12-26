package traffic

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"

	"lk-network-lab/internal/runner"
)

// The SFU serves signaling on loopback and media on a local private IPv4
// interface. The stock SDK does not gather loopback ICE candidates.
// Each TLS endpoint runs its own authenticated worker and SDK clients.
func TestLocalCoordinatedMedia(t *testing.T) {
	bin := os.Getenv("QA_TEST_SERVER")
	if bin == "" {
		t.Skip("set QA_TEST_SERVER and build dist/qa.ivf to enable")
	}
	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	local := os.Getenv("QA_TEST_IP")
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip string
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if ok && n.IP.To4() != nil && n.IP.IsPrivate() && (local == "" || local == n.IP.String()) {
			ip = n.IP.String()
			break
		}
	}
	if ip == "" {
		t.Fatal("QA_TEST_IP must select a private IPv4 address on this machine")
	}
	pattern, err := Load("../../dist/qa.ivf")
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := tcp.Addr().(*net.TCPAddr).Port
	udp, err := net.ListenPacket("udp4", ip+":0")
	if err != nil {
		tcp.Close()
		t.Fatal(err)
	}
	media := udp.LocalAddr().(*net.UDPAddr).Port
	tcp.Close()
	udp.Close()
	secret := make([]byte, 32)
	rand.Read(secret)
	target := Target{Key: "qaTest", Secret: hex.EncodeToString(secret), URL: fmt.Sprintf("http://127.0.0.1:%d", port)}
	cfg := fmt.Sprintf(`port: %d
bind_addresses: ["127.0.0.1"]
rtc:
  node_ip: %s
  use_external_ip: false
  udp_port: %d
  tcp_port: 0
  ips:
    includes: ["%s/32"]
  stun_servers: ["127.0.0.1:%d"]
keys:
  qaTest: %s
logging:
  level: error
`, port, ip, media, ip, media, target.Secret)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	proc := exec.CommandContext(ctx, bin)
	proc.Env = []string{"LIVEKIT_CONFIG=" + cfg}
	for _, key := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "HOME", "USERPROFILE"} {
		if v := os.Getenv(key); v != "" {
			proc.Env = append(proc.Env, key+"="+v)
		}
	}
	stopSFU, err := runner.StartFixture(proc)
	if err != nil {
		t.Fatal(err)
	}
	defer stopSFU()
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("local SFU startup timed out")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var workers []Worker
	for range 2 {
		rand.Read(secret)
		key := hex.EncodeToString(secret)
		srv := httptest.NewTLSServer(Handler(target, pattern, key))
		defer srv.Close()
		workers = append(workers, Worker{Address: srv.URL, Token: key, client: srv.Client()})
	}
	q := Work{ID: "integration", Plan: Plan{Rooms: 5, Peers: 3, Publishers: 2, Subscriptions: 2, Rate: 3, Seconds: 6}}
	var baseline time.Time
	r := Dispatch(ctx, q, workers, func(v Report) {
		if v.Stage == "holding" && v.Active == 15 && v.ServerActive == 15 && v.RecentEdges == 20 && baseline.IsZero() {
			baseline = time.Now()
		}
	})
	if r.Stage != "passed" || !r.Released || r.Failed != 0 || len(r.Rooms) != 5 || r.Joined != 15 || r.RecentEdges != 20 || baseline.IsZero() || time.Since(baseline) < 6*time.Second {
		t.Fatalf("unexpected counts or overlap: stage=%s error=%q active=%d server=%d edges=%d rooms=%d", r.Stage, r.Error, r.Active, r.ServerActive, r.RecentEdges, len(r.Rooms))
	}
	t.Logf("two TLS workers across %d rooms: SDK=%d SFU=%d subscriptions=%d, shared interval and drain %v", len(r.Rooms), r.Active, r.ServerActive, r.RecentEdges, time.Since(baseline).Round(time.Millisecond))
	for _, worker := range workers {
		if !worker.ready(ctx) {
			t.Fatal("worker still active")
		}
	}
}
