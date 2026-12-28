package physical

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"lk-network-lab/internal/virtual"
)

type bench struct {
	host   string
	udp    int
	launch virtual.Launch
	status virtual.Status
	node   *virtual.SFU
	proxy  *httputil.ReverseProxy
}

func virtualDesign(host string) Design {
	top := DefaultTopology()
	top.Gateway = "PVE gateway"
	top.Switch = "Linux bridge"
	top.Links[0].Name, top.Links[0].SSID = "Virtual access A", ""
	top.Links[1].Name, top.Links[1].SSID = "Virtual access B", ""
	d := DesignFrom(top)
	d.Network.Devices[1].Name = "Lab SFU"
	d.Network.Devices[1].IP = host
	d.Network.Devices = append(d.Network.Devices,
		Device{ID: "phone-a", Kind: "client", Name: "Virtual A", IP: "10.61.10.20"},
		Device{ID: "phone-b", Kind: "client", Name: "Virtual B", IP: "10.61.20.20"})
	d.Network.Connections = append(d.Network.Connections,
		Cable{From: "phone-a", To: "ap-1"}, Cable{From: "phone-b", To: "ap-2"})
	return d
}

// OpenPVE seeds a separate, persistent inventory only on first use.
func OpenPVE(dir, enrollment string, launch virtual.Launch) (*Controller, error) {
	var cfg ControllerConfig
	if err := readJSON(filepath.Join(enrollment, "controller.json"), &cfg); err != nil {
		return nil, err
	}
	a, err := privateAddress(cfg.Listen)
	if err != nil || !cfg.validPVE() || launch == nil {
		return nil, errors.New("invalid PVE enrollment")
	}
	host := a.Addr().String()
	c, err := Open(dir, true)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.bench = &bench{host: host, udp: cfg.MediaUDP, launch: launch}
	c.bench.status.Peers = [2]virtual.Endpoint{{ID: "a"}, {ID: "b"}}
	if _, e := os.Stat(filepath.Join(dir, "topology.json")); os.IsNotExist(e) {
		layout, e := Analyze(virtualDesign(host))
		if e == nil {
			e = persist(filepath.Join(dir, "topology.json"), designFile{Topology: layout.Topology, Saved: time.Now().UnixMilli()})
		}
		if e == nil {
			e = c.readDesigns()
		}
		err = e
	} else if e != nil {
		err = e
	}
	c.mu.Unlock()
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Controller) callStatus(now time.Time) *virtual.Status {
	b := c.bench
	if b == nil {
		return nil
	}
	s := b.status
	for i, p := range s.Peers {
		s.Peers[i].Online = p.Seen != 0 && now.UnixMilli()-p.Seen < virtual.Lease.Milliseconds()
		s.Peers[i].Fresh = s.Peers[i].Online && now.UnixMilli()-p.Seen < 2500
	}
	if b.node != nil {
		s.Rows = b.node.Rows()
	}
	return &s
}

const recoveryWait = 8 * time.Second

// A full port outage can force the phone to obtain another grant and
// negotiate ICE again. This only extends observation after switch cleanup.
func recoveryWindow(r *Report) time.Duration {
	if r.Move != nil && int64(r.Duration) >= virtual.Lease.Milliseconds() {
		return 25 * time.Second
	}
	return recoveryWait
}

// MediaRecovery is separate from the gateway's cleanup receipt. The time
// between these observations includes the endpoint's polling interval.
type MediaRecovery struct {
	RemovedAt int64           `json:"removedAt"`
	CheckedAt int64           `json:"checkedAt"`
	Confirmed bool            `json:"confirmed"`
	After     *virtual.Status `json:"after,omitempty"`
}

func (c *Controller) mediaReturned(r *Report, now time.Time) bool {
	if r.Recovery == nil || r.VirtualStart == nil || len(r.Samples) == 0 || !c.mediaReady(now) || c.bench.status.Call != r.VirtualStart.Call {
		return false
	}
	before := r.Samples[len(r.Samples)-1].Virtual
	if before == nil {
		return false
	}
	for i, p := range c.bench.status.Peers {
		prev := before.Peers[i]
		if p.Seen-p.Gap <= r.Recovery.RemovedAt || p.Seen <= prev.Seen || p.SID == prev.SID && p.Received <= prev.Received {
			return false
		}
	}
	return true
}

func (c *Controller) recordRecovery(r *Report, now time.Time) {
	if r.Recovery == nil {
		return
	}
	r.Recovery.CheckedAt = now.UnixMilli()
	r.Recovery.Confirmed = c.mediaReturned(r, now)
	r.Recovery.After = c.callStatus(now)
}

func (c *Controller) mediaReady(now time.Time) bool {
	b := c.bench
	if b == nil || b.node == nil {
		return false
	}
	for _, p := range c.callStatus(now).Peers {
		if !p.Fresh || p.Call != b.status.Call || !p.Joined || p.Received == 0 || p.Gap >= 1000 {
			return false
		}
	}
	return true
}

func (c *Controller) callBusy() bool {
	return c.bench != nil && (c.bench.status.Starting || c.bench.node != nil)
}

// Freeze the per-run slice before the SFU process disappears. Transport
// counters remain cumulative for the call, so retain the initial counters.
func (c *Controller) attachMedia(r *Report) {
	b := c.bench
	if r == nil || r.VirtualStart == nil || b == nil || b.node == nil || b.status.Call != r.VirtualStart.Call || b.node.Read == nil {
		return
	}
	r.SFURows = b.node.Read(r.VirtualStart.Rows)
	names := map[string]string{}
	remember := func(s *virtual.Status) {
		if s == nil || s.Call != r.VirtualStart.Call {
			return
		}
		for _, peer := range s.Peers {
			if peer.SID != "" {
				names[peer.SID] = "virtual-" + peer.ID
			}
		}
	}
	remember(r.VirtualStart)
	for _, sample := range r.Samples {
		remember(sample.Virtual)
	}
	if r.Recovery != nil {
		remember(r.Recovery.After)
	}
	remember(&b.status)
	for i, x := range r.SFURows {
		if name, ok := names[x.Peer]; ok {
			r.SFURows[i].Peer = name
		}
	}
}

func (c *Controller) stopCall() {
	b := c.bench
	if b == nil || b.node == nil {
		return
	}
	if c.active != nil && c.active.State == "recovering" {
		c.finish("completed", "", time.Now())
	} else {
		c.attachMedia(c.active)
	}
	b.node.Stop()
	b.node = nil
	b.proxy = nil
	b.status.Until = 0
	b.status.Call = ""
	for i := range b.status.Peers {
		b.status.Peers[i].Heartbeat = virtual.Heartbeat{}
	}
}

func (c *Controller) expireCall(now time.Time) {
	b := c.bench
	if b == nil || b.node == nil {
		return
	}
	if now.UnixMilli() >= b.status.Until || now.Sub(c.last) >= Lease || !c.agent.Enabled || !c.policyReady() {
		c.stopCall()
		return
	}
	select {
	case <-b.node.Done:
		c.stopCall()
	default:
	}
}

func (c *Controller) canCall(now time.Time) bool {
	if c.closed || c.bench == nil || !c.agent.Enabled || now.Sub(c.last) >= Lease || !c.policyReady() || c.deployments.Pending != nil || c.active != nil {
		return false
	}
	for _, p := range c.callStatus(now).Peers {
		if !p.Fresh {
			return false
		}
		if port, ok := findPort(c.agent.Ports, p.ID); !ok || !port.Up {
			return false
		}
	}
	return true
}

// SetCall starts one fixed pair of endpoints, or stops exactly the call
// selected in the browser. Slow process startup never blocks gateway leases.
func (c *Controller) SetCall(start bool, id string) (*virtual.Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.advance(now)
	b := c.bench
	if b == nil || c.closed {
		return nil, errors.New("virtual calls are disabled")
	}
	if !start {
		if id == "" || id != b.status.Call {
			return nil, errors.New("virtual call changed; refresh and try again")
		}
		c.stopCall()
		return c.callStatus(now), nil
	}
	if id != "" || c.callBusy() || !c.canCall(now) {
		return nil, errors.New("a virtual call needs two online peers, an idle gateway and a deployed policy")
	}
	var raw [12]byte
	rand.Read(raw[:])
	id = hex.EncodeToString(raw[:])
	session := c.session
	b.status.Starting = true
	c.mu.Unlock()
	node, err := b.launch(b.host, b.udp, id)
	c.mu.Lock()
	b.status.Starting = false
	if err != nil {
		return nil, err
	}
	now = time.Now()
	if session != c.session || !c.canCall(now) {
		node.Stop()
		return nil, errors.New("virtual gateway changed during startup")
	}
	origin, e := url.Parse(node.Origin)
	if e != nil || origin.Scheme != "http" || origin.Hostname() != "127.0.0.1" || origin.Port() == "" {
		node.Stop()
		return nil, errors.New("invalid virtual signaling origin")
	}
	b.proxy = httputil.NewSingleHostReverseProxy(origin)
	b.proxy.ErrorLog = log.New(io.Discard, "", 0)
	b.node = node
	b.status.Call = id
	b.status.Until = now.Add(virtual.Duration).UnixMilli()
	return c.callStatus(now), nil
}

var peerSID = regexp.MustCompile(`^PA_[A-Za-z0-9_-]{1,48}$`)

func (c *Controller) peerPoll(i int, h virtual.Heartbeat) (virtual.Grant, error) {
	var grant virtual.Grant
	if h.SID != "" && !peerSID.MatchString(h.SID) || h.Call != "" && !reportName.MatchString(h.Call) || h.Gap < 0 || h.Longest < 0 || h.Gap > virtual.Duration.Milliseconds()*2 || h.Longest > virtual.Duration.Milliseconds()*2 {
		return grant, errors.New("invalid peer telemetry")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.expireCall(now)
	b := c.bench
	p := &b.status.Peers[i]
	if b.node == nil || h.Call == b.status.Call || h.Call == "" {
		p.Seen = now.UnixMilli()
	}
	if b.node != nil && !c.closed {
		grant = virtual.Grant{Call: b.status.Call, Token: b.node.Tokens[i]}
		if h.Call == grant.Call {
			p.Heartbeat = h
		} else if h.Call == "" {
			// A restarted client must explicitly join again.
			p.Heartbeat = virtual.Heartbeat{}
		}
	}
	return grant, nil
}

func (c *Controller) servePeer(w http.ResponseWriter, r *http.Request, id string) {
	i := int(id[0] - 'a')
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "POST" && r.URL.Path == "/v1/peer" {
		var h virtual.Heartbeat
		if decode(http.MaxBytesReader(w, r.Body, 4096), &h) != nil {
			http.Error(w, "invalid peer sample", 400)
			return
		}
		g, err := c.peerPoll(i, h)
		if err != nil {
			http.Error(w, "invalid peer sample", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(g)
		return
	}
	// The proxy cannot reach other LiveKit APIs or arbitrary backends. Both
	// the TLS identity and the issued room-scoped credential must match.
	if r.Method == "GET" && (r.URL.Path == "/rtc" || r.URL.Path == "/rtc/validate") && r.URL.RawPath == "" {
		c.mu.Lock()
		b := c.bench
		proxy := b.proxy
		ok := b.node != nil && r.Header.Get("Authorization") == "Bearer "+b.node.Tokens[i]
		c.mu.Unlock()
		if ok {
			proxy.ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}
