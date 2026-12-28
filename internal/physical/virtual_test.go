package physical

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lk-network-lab/internal/physnet"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/virtual"
)

func virtualFixture(t *testing.T, launch virtual.Launch) (*Controller, Hello) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "enrollment")
	if err := PairPVE(dir, "192.168.50.10:19447", "192.168.50.11", 19448); err != nil {
		t.Fatal(err)
	}
	c, err := OpenPVE(t.TempDir(), filepath.Join(dir, "controller"), launch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	h := enrolled()
	if _, err = c.Sync(h); err != nil {
		t.Fatal(err)
	}
	w, err := c.Workspace(nil)
	if err != nil || len(w.Problems) != 0 || len(w.Network.Devices) != 7 {
		t.Fatalf("incorrect initial design: %v, %v", err, w.Problems)
	}
	h.Management = &Management{Applied: &w.Policy}
	if _, err = c.Sync(h); err != nil || !c.Status().PolicyReady {
		t.Fatal("policy not applied", err)
	}
	return c, h
}

func virtualNode() *virtual.SFU {
	return &virtual.SFU{Origin: "http://127.0.0.1:12345", Tokens: [2]string{"grant-for-a", "grant-for-b"}, Stop: func() {}, Rows: func() int { return 0 }}
}

func connectPeers(t *testing.T, c *Controller, call string) {
	t.Helper()
	for i, id := range []string{"a", "b"} {
		h := virtual.Heartbeat{}
		if call != "" {
			h = virtual.Heartbeat{Call: call, Joined: true, SID: "PA_" + id, Received: 42}
		}
		g, e := c.peerPoll(i, h)
		if e != nil || g.Call != call || (call != "" && g.Token != "grant-for-"+id) {
			t.Fatalf("bad registration for %s", id)
		}
	}
}

func TestPVEMediaLifecycle(t *testing.T) {
	var stopped atomic.Int32
	c, h := virtualFixture(t, func(host string, port int, id string) (*virtual.SFU, error) {
		if host != "192.168.50.10" || port != 19448 || !reportName.MatchString(id) {
			t.Error("SFU launch lost enrollment")
		}
		n := virtualNode()
		n.Rows = func() int { return 12 }
		n.Read = func(start int) []result.Row {
			if start != 12 {
				t.Errorf("row baseline = %d", start)
			}
			return []result.Row{{Kind: "traffic", Peer: "PA_a", Packets: 45}, {Kind: "traffic", Peer: "PA_b", Packets: 48}}
		}
		n.Stop = func() { stopped.Add(1) }
		return n, nil
	})
	q := requestFor(t, c.Status().Topology, true)
	if _, err := c.Start(q); err == nil {
		t.Fatal("started impairment before call")
	}
	if _, err := c.SetCall(true, ""); err == nil {
		t.Fatal("launched without phones")
	}
	connectPeers(t, c, "")
	s, err := c.SetCall(true, "")
	if err != nil || !reportName.MatchString(s.Call) {
		t.Fatal(err)
	}
	if _, err = c.Start(q); err == nil {
		t.Fatal("started before receiving RTP")
	}
	if _, err = c.SetCall(true, ""); err == nil {
		t.Fatal("duplicate SFU")
	}
	if _, err = c.SetCall(false, "stale"); err == nil {
		t.Fatal("stale stop")
	}
	if _, err = c.SaveDesign(DesignFrom(c.Status().Topology)); err == nil {
		t.Fatal("edited a running workspace")
	}
	connectPeers(t, c, s.Call)
	if _, err = c.peerPoll(0, virtual.Heartbeat{Call: s.Call, SID: "invalid"}); err == nil {
		t.Fatal("invalid SID")
	}
	before := c.Status().Virtual
	if _, err = c.peerPoll(0, virtual.Heartbeat{Call: strings.Repeat("0", 24), Received: 4321}); err != nil {
		t.Fatal(err)
	}
	if c.Status().Virtual.Peers[0].Received != before.Peers[0].Received {
		t.Fatal("stale call replaced current sample")
	}
	r, err := c.Start(q)
	if err != nil {
		t.Fatal(err)
	}
	if r.JoinID != "pve-"+s.Call {
		t.Fatal("missing correlation")
	}
	if d, e := c.Sync(h); e != nil || d.Start == nil {
		t.Fatal(e)
	}
	h.RunID, h.State = r.ID, "running"
	if _, err = c.Sync(h); err != nil {
		t.Fatal(err)
	}
	if _, err = c.SetCall(false, s.Call); err != nil {
		t.Fatal(err)
	}
	h.State = "completed"
	if _, err = c.Sync(h); err != nil {
		t.Fatal(err)
	}
	data, err := c.Report(r.ID)
	var report Report
	if err != nil || json.Unmarshal(data, &report) != nil || report.VirtualStart == nil || report.VirtualStart.Call != s.Call || len(report.SFURows) != 2 || report.SFURows[0].Peer != "virtual-a" || report.SFURows[1].Peer != "virtual-b" {
		t.Fatal("missing mapped SFU samples")
	}
	if len(report.Samples) < 1 || report.Samples[0].Virtual.Peers[1].Received != 42 || strings.Contains(string(data), "grant-for") {
		t.Fatal("unsafe or incomplete public report")
	}
	if stopped.Load() != 1 || c.Status().Virtual.Call != "" {
		t.Fatal("call not stopped")
	}
}

func TestPVERecoveryWindow(t *testing.T) {
	r := &Report{Run: Run{Duration: 12000}}
	if recoveryWindow(r) != 8*time.Second {
		t.Fatal("media shaping should not extend the observation period")
	}
	r.Move = &physnet.Move{}
	if recoveryWindow(r) != 25*time.Second {
		t.Fatal("port outage needs enough time to rejoin after lease expiry")
	}
	r.Duration = 3500
	if recoveryWindow(r) != 8*time.Second {
		t.Fatal("short moves should retain the usual observation period")
	}
}

func TestPVERecoveryNeedsFreshPackets(t *testing.T) {
	for _, mode := range []string{"online", "timeout", "end-call"} {
		t.Run(mode, func(t *testing.T) {
			c, h := virtualFixture(t, func(string, int, string) (*virtual.SFU, error) { return virtualNode(), nil })
			connectPeers(t, c, "")
			status, e := c.SetCall(true, "")
			if e != nil {
				t.Fatal(e)
			}
			connectPeers(t, c, status.Call)
			r, e := c.Start(requestFor(t, c.Status().Topology, true))
			if e != nil {
				t.Fatal(e)
			}
			if d, e := c.Sync(h); e != nil || d.Start == nil {
				t.Fatal("start missing")
			}
			h.RunID, h.State = r.ID, "completed"
			if d, e := c.Sync(h); e != nil || d.Ack != r.ID || d.LeaseID != "" {
				t.Fatal("cleanup was not acknowledged immediately")
			}
			h.RunID, h.State = "", ""
			if d, e := c.Sync(h); e != nil || d.Start != nil || d.LeaseID != "" {
				t.Fatal("recovery observation redispatched a network command")
			}
			check := func() {
				if a := c.Status().Active; a == nil || a.State != "recovering" {
					t.Fatal("accepted stale observations")
				}
			}
			check()
			// Advance the recorded cleanup instant instead of racing a millisecond clock.
			c.mu.Lock()
			c.active.Recovery.RemovedAt -= 200
			c.mu.Unlock()
			for i, id := range []string{"PA_a", "PA_b"} {
				hb := virtual.Heartbeat{Call: status.Call, Joined: true, SID: id, Received: 43, Gap: 10}
				if i == 1 {
					hb.Received = 42
				}
				if _, e := c.peerPoll(i, hb); e != nil {
					t.Fatal(e)
				}
			}
			check()
			switch mode {
			case "online":
				if _, e := c.peerPoll(1, virtual.Heartbeat{Call: status.Call, Joined: true, SID: "PA_b", Received: 90, Gap: 10, Longest: 3510}); e != nil {
					t.Fatal(e)
				}
			case "timeout":
				c.mu.Lock()
				c.active.Recovery.RemovedAt -= recoveryWait.Milliseconds()
				c.mu.Unlock()
			case "end-call":
				if _, e := c.SetCall(false, status.Call); e != nil {
					t.Fatal(e)
				}
			}
			if c.Status().Active != nil {
				t.Fatal("recovery never ended")
			}
			data, e := c.Report(r.ID)
			var report Report
			if e != nil || json.Unmarshal(data, &report) != nil || report.State != "completed" || report.Recovery == nil || report.Recovery.Confirmed != (mode == "online") {
				t.Fatal("incorrect media recovery outcome")
			}
			if mode == "online" && report.Recovery.After.Peers[1].Longest != 3510 {
				t.Fatal("late recovery sample missing")
			}
		})
	}
}

func TestPVEDispatchRechecksTheMediaBaseline(t *testing.T) {
	c, h := virtualFixture(t, func(string, int, string) (*virtual.SFU, error) { return virtualNode(), nil })
	connectPeers(t, c, "")
	s, err := c.SetCall(true, "")
	if err != nil {
		t.Fatal(err)
	}
	connectPeers(t, c, s.Call)
	q := requestFor(t, c.Status().Topology, true)
	if _, err = c.Start(q); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.bench.status.Peers[1].Seen -= 3000
	c.mu.Unlock()
	d, err := c.Sync(h)
	if err != nil || d.Start != nil || d.LeaseID != "" {
		t.Fatal("dispatched with delayed samples")
	}
	st := c.Status()
	if st.Active != nil || len(st.History) != 1 || st.History[0].State != "failed" || !st.Virtual.Peers[1].Online || st.Virtual.Peers[1].Fresh {
		t.Fatal("stale baseline was not flagged")
	}
	if _, err = c.peerPoll(1, virtual.Heartbeat{}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Start(q); err == nil {
		t.Fatal("restarted process inherited old media")
	}
}

func TestPVESupervision(t *testing.T) {
	for _, reason := range []string{"timeout", "lease", "shutdown", "exit", "gateway"} {
		t.Run(reason, func(t *testing.T) {
			done := make(chan struct{})
			var stopped atomic.Int32
			c, h := virtualFixture(t, func(string, int, string) (*virtual.SFU, error) {
				n := virtualNode()
				n.Done = done
				n.Stop = func() { stopped.Add(1) }
				return n, nil
			})
			connectPeers(t, c, "")
			if _, err := c.SetCall(true, ""); err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "timeout":
				c.mu.Lock()
				c.bench.status.Until = time.Now().Add(-time.Second).UnixMilli()
				c.mu.Unlock()
			case "lease":
				c.mu.Lock()
				c.last = time.Now().Add(-Lease)
				c.mu.Unlock()
			case "shutdown":
				c.Close()
			case "exit":
				close(done)
			case "gateway":
				h.Enabled = false
				if _, err := c.Sync(h); err != nil {
					t.Fatal(err)
				}
			}
			if c.Status().Virtual.Call != "" || stopped.Load() != 1 {
				t.Fatal("SFU kept running")
			}
			c.Close()
			if stopped.Load() != 1 {
				t.Fatal("double stop")
			}
		})
	}
}

func TestPVECertificateRolesAndProxy(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer up.Close()
	c, _ := virtualFixture(t, func(string, int, string) (*virtual.SFU, error) {
		n := virtualNode()
		n.Origin = up.URL
		return n, nil
	})
	connectPeers(t, c, "")
	if _, err := c.SetCall(true, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, cn, token string
		want                    int
	}{
		{"POST", "/v1/sync", "peer-a", "", 404},
		{"POST", "/v1/peer", "gateway", "", 404},
		{"POST", "/v1/peer", "peer-c", "", 404},
		{"POST", "/v1/peer", "peer-a", "", 200},
		{"GET", "/rtc", "gateway", "grant-for-a", 404},
		{"GET", "/rtc", "peer-b", "grant-for-a", 404},
		{"GET", "/rtc", "peer-a", "grant-for-a", 204},
		{"GET", "/rtc/validate", "peer-b", "grant-for-b", 204},
		{"GET", "/twirp/livekit.RoomService/ListRooms", "peer-a", "grant-for-a", 404},
	} {
		req := httptest.NewRequest(tc.method, "https://lab"+tc.path, strings.NewReader("{}"))
		req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{Subject: pkix.Name{CommonName: tc.cn}}}}}
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		c.syncHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("role %s on %s got HTTP %d, want %d", tc.cn, tc.path, w.Code, tc.want)
		}
	}
}

func TestPVEEnrollmentAndPersistence(t *testing.T) {
	const addr = "192.168.10.8:19447"
	for _, q := range []ControllerConfig{{Listen: addr, Source: "203.0.113.1", MediaUDP: 19448}, {Listen: addr, Source: "192.168.10.8", MediaUDP: 19448}, {Listen: addr, Source: "192.168.10.7", MediaUDP: 9443}, {Listen: addr, Source: "192.168.10.7", MediaUDP: 19447}} {
		if q.validPVE() {
			t.Error("invalid PVE enrollment accepted")
		}
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := PairPVE(dir, addr, "192.168.10.9", 19448); err != nil {
		t.Fatal(err)
	}
	if _, err := PeerIdentity(filepath.Join(dir, "peer-b"), addr, "a"); err == nil {
		t.Fatal("wrong peer key")
	}
	if _, err := PeerIdentity(filepath.Join(dir, "gateway"), addr, "b"); err == nil {
		t.Fatal("gateway treated as phone")
	}
	if _, err := PeerIdentity(filepath.Join(dir, "peer-b"), addr, "b"); err != nil {
		t.Fatal(err)
	}
	g, err := LoadGateway(filepath.Join(dir, "gateway"), t.TempDir())
	if err != nil || !g.cfg.Managed || g.cfg.Network.UDP != 19448 || len(g.cfg.Network.Bridge.Ports) != 2 {
		t.Fatal("invalid PVE gateway", err)
	}
	data := t.TempDir()
	open := func() *Controller {
		c, err := OpenPVE(data, filepath.Join(dir, "controller"), func(string, int, string) (*virtual.SFU, error) { return virtualNode(), nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	c := open()
	d := DesignFrom(c.Status().Topology)
	d.Network.Devices[0].Name = "Custom virtual"
	if _, err = c.SaveDesign(d); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c = open()
	if c.Status().Topology.Gateway != "Custom virtual" {
		t.Fatal("lost saved inventory")
	}
}

func TestSourceFilter(t *testing.T) {
	for _, allow := range []string{"127.0.0.1", "192.168.10.9"} {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		s := &sourceListener{Listener: ln, allowed: netip.MustParseAddr(allow)}
		conn, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
		if err != nil {
			ln.Close()
			t.Fatal(err)
		}
		ln.SetDeadline(time.Now().Add(300 * time.Millisecond))
		in, e := s.Accept()
		if in != nil {
			in.Close()
		}
		conn.Close()
		ln.Close()
		if (e == nil) != (allow == "127.0.0.1") {
			t.Fatal("source filter mismatch")
		}
	}
}
