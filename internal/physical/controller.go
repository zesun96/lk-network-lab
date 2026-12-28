package physical

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
	"lk-network-lab/internal/virtual"
)

// TrafficPoint contains no station detail. The controller keeps one minute
// in memory so opening a second browser shows the same recent port history.
type TrafficPoint struct {
	At    int64  `json:"at"`
	Ports []Port `json:"ports"`
}

type Status struct {
	Virtual     *virtual.Status `json:"virtual,omitempty"`
	Managed     bool            `json:"managed"`
	PolicyReady bool            `json:"policyReady"`
	Publishing  bool            `json:"publishing"`
	Recent      []TrafficPoint  `json:"recent,omitempty"`
	Now         int64           `json:"now"`
	Topology    Topology        `json:"topology"`
	Agent       Agent           `json:"agent"`
	Active      *Run            `json:"active"`
	History     []Run           `json:"history"`
}

type Controller struct {
	bench       *bench
	mu          sync.Mutex
	dir         string
	topology    Topology
	saved       int64
	versions    []SavedDesign
	management  *Management
	deployments deploymentLog
	dispatch    dispatch
	recent      []TrafficPoint
	agent       Agent
	session     string
	last        time.Time
	active      *Report
	begin       time.Time
	stopAt      time.Time
	sent        bool
	history     []Run
	closed      bool
	done        chan struct{}
}

func persist(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var stationName = regexp.MustCompile("^sta-[a-f0-9]{16}$")
var reportName = regexp.MustCompile("^[0-9a-f]{24}$")

func (c *Controller) reportFile(id string) string { return filepath.Join(c.dir, "run-"+id+".json") }
func Open(dir string, configured bool) (*Controller, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	c := &Controller{dir: dir, topology: DefaultTopology(), history: []Run{}, done: make(chan struct{}), agent: Agent{Configured: configured, Ports: []Port{}, Readings: []physmetrics.Reading{}}}
	if err := c.readDesigns(); err != nil {
		return nil, err
	}
	if err := c.readDeployments(); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		id := strings.TrimSuffix(strings.TrimPrefix(file.Name(), "run-"), ".json")
		if file.Name() != "run-"+id+".json" || !reportName.MatchString(id) || !file.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(c.reportFile(id))
		if err != nil {
			return nil, err
		}
		var r Report
		if json.Unmarshal(data, &r) != nil || r.ID != id {
			return nil, errors.New("invalid physical run file")
		}
		if r.Finished == 0 {
			r.State = "expired"
			r.Error = "controller restarted; gateway lease revoked"
			r.Finished = time.Now().UnixMilli()
			if err := persist(c.reportFile(id), r); err != nil {
				return nil, err
			}
		}
		c.history = append(c.history, r.Run)
	}
	slices.SortFunc(c.history, func(a, b Run) int {
		if a.Started > b.Started {
			return -1
		}
		if a.Started < b.Started {
			return 1
		}
		return 0
	})
	c.trim()
	go c.loop()
	return c, nil
}
func (c *Controller) trim() {
	for len(c.history) > HistoryLimit {
		last := len(c.history) - 1
		os.Remove(c.reportFile(c.history[last].ID))
		c.history = c.history[:last]
	}
}
func (c *Controller) loop() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			c.mu.Lock()
			c.advance(time.Now())
			c.mu.Unlock()
		}
	}
}
func (c *Controller) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.stopCall()
	close(c.done)
	if c.deployments.Pending != nil {
		_ = c.endDeployment(time.Now(), "unknown", "controller stopped before acknowledgement")
	}
	if c.active != nil {
		c.finish("expired", "controller stopped; gateway lease revoked", time.Now())
	}
}
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.advance(now)
	s := Status{Now: now.UnixMilli(), Topology: c.topology, Agent: c.agent, History: slices.Clone(c.history)}
	s.Agent.Online = now.Sub(c.last) < Lease
	s.Virtual = c.callStatus(now)
	s.Managed = c.management != nil
	s.Publishing = c.deployments.Pending != nil
	s.PolicyReady = s.Agent.Online && c.policyReady()
	if s.Agent.Online {
		s.Recent = slices.Clone(c.recent)
	}
	if c.active != nil {
		r := c.active.Run
		s.Active = &r
	}
	return s
}
func (c *Controller) Update(t Topology) (Topology, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.Network != nil || c.topology.Network != nil {
		return Topology{}, errors.New("edit device wiring in the network designer")
	}
	return c.saveTopology(t)
}
func (c *Controller) Report(id string) ([]byte, error) {
	if !reportName.MatchString(id) {
		return nil, errors.New("unknown report")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active != nil && c.active.ID == id {
		return json.Marshal(c.active)
	}
	return os.ReadFile(c.reportFile(id))
}
func (c *Controller) Start(q Request) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.active != nil || c.deployments.Pending != nil {
		return Run{}, errors.New("another physical run is active or stopping")
	}
	if !q.Live {
		q.ExpectedSubnet = ""
	}
	p, err := Compile(c.topology, q)
	if err != nil {
		return Run{}, err
	}
	if p.Fingerprint != q.Fingerprint {
		return Run{}, errors.New("preview this plan before starting")
	}
	now := time.Now()
	if q.Live {
		if !c.agent.Configured || !c.agent.Enabled || now.Sub(c.last) >= Lease {
			return Run{}, errors.New("gateway is unavailable or read-only")
		}
		if err := c.authorization(q.Target, q.Client, p.Duration); err != nil {
			return Run{}, err
		}
		idx := slices.IndexFunc(c.agent.Ports, func(port Port) bool { return port.ID == q.Target && port.Up })
		if idx < 0 {
			return Run{}, errors.New("test port is down or missing")
		}
		if q.ExpectedSubnet != c.agent.Ports[idx].Subnet {
			return Run{}, errors.New("gateway subnet changed; confirm the physical target again")
		}
		if q.Client != "" {
			subnet := netip.MustParsePrefix(c.agent.Ports[idx].Subnet)
			ip := netip.MustParseAddr(q.Client)
			if !subnet.Contains(ip) || ip == subnet.Addr() || !subnet.Contains(ip.Next()) {
				return Run{}, errors.New("client is not a host on the selected test network")
			}
		}
	}
	r := &Report{Run: Run{Mapping: q.Mapping, Name: q.Plan.Name, Started: now.UnixMilli(), Duration: p.Duration, Fingerprint: p.Fingerprint, JoinID: q.JoinID, Live: q.Live, Subnet: q.ExpectedSubnet}, Topology: c.topology, Plan: q.Plan, Steps: p.Steps, Warnings: p.Warnings, Confirmed: []int{}, Samples: []Sample{}}
	return c.startReport(r, now)
}

func (c *Controller) startReport(r *Report, now time.Time) (Run, error) {
	var id [12]byte
	rand.Read(id[:])
	r.ID = hex.EncodeToString(id[:])
	r.State = "pending"
	if r.Live {
		if c.bench != nil && r.Move == nil {
			if !c.mediaReady(now) {
				return Run{}, errors.New("start a virtual call and wait for both phones to receive audio")
			}
			if c.bench.status.Until-now.UnixMilli() < int64(r.Duration)+2000 {
				return Run{}, errors.New("start a new call to cover the full test duration")
			}
			if r.Target != "a" && r.Target != "b" || r.Client != "" && r.Client != map[string]string{"a": "10.61.10.20", "b": "10.61.20.20"}[r.Target] {
				return Run{}, errors.New("choose the virtual phone on the selected test link")
			}
		}
		r.ControlStart = c.agent.Control
		r.Policy = c.management.fingerprint()
		if c.bench != nil && c.bench.node != nil {
			r.VirtualStart = c.callStatus(now)
			if r.JoinID == "" {
				r.JoinID = "pve-" + r.VirtualStart.Call
			}
		}
	}
	if !r.Live {
		r.State = "running"
	}
	if persist(c.reportFile(r.ID), r) != nil {
		return Run{}, errors.New("could not write physical run record")
	}
	c.active = r
	c.begin = now
	c.stopAt = time.Time{}
	c.sent = false
	c.advance(time.Now())
	return r.Run, nil
}
func (c *Controller) Stop(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.ID != id {
		return errors.New("run is no longer active")
	}
	if c.active.State == "recovering" {
		c.finish("completed", "", time.Now())
		return nil
	}
	if c.active.Finished != 0 {
		return errors.New("report storage failure")
	}
	if c.active.Live && c.sent {
		if c.stopAt.IsZero() {
			c.stopAt = time.Now()
			c.active.State = "stopping"
		}
	} else {
		c.finish("stopped", "", time.Now())
	}
	return nil
}
func (c *Controller) finish(state, msg string, now time.Time) {
	r := c.active
	if r.Finished == 0 {
		r.State = state
		r.Error = msg
		r.Finished = now.UnixMilli()
		c.recordRecovery(r, now)
		c.attachMedia(r)
	}
	if persist(c.reportFile(r.ID), r) != nil {
		r.State = "failed"
		r.Error = "could not persist the report"
		return
	}
	c.history = append([]Run{r.Run}, c.history...)
	c.trim()
	c.active = nil
}
func (c *Controller) advance(now time.Time) {
	c.expireCall(now)
	if c.deployments.Pending != nil && !now.Before(c.dispatch.until) {
		_ = c.endDeployment(now, "unknown", "no gateway acknowledgement before timeout")
	}
	r := c.active
	if r == nil {
		return
	}
	if r.Finished != 0 {
		c.finish(r.State, r.Error, now)
		return
	}
	if r.State == "recovering" {
		if c.mediaReturned(r, now) || now.UnixMilli()-r.Recovery.RemovedAt >= recoveryWindow(r).Milliseconds() {
			c.finish("completed", "", now)
		}
		return
	}
	elapsed := int(now.Sub(c.begin).Milliseconds())
	if !r.Live {
		r.Elapsed = min(r.Duration, elapsed)
		if r.Move != nil && r.Applied == 0 {
			r.Applied = 1
			r.Confirmed = []int{0}
		}
		for r.Applied < len(r.Steps) && r.Steps[r.Applied].At <= r.Elapsed {
			r.Confirmed = append(r.Confirmed, r.Elapsed)
			r.Applied++
		}
		if elapsed >= r.Duration {
			c.finish("completed", "", now)
		}
		return
	}
	if now.Sub(c.last) > 2*Lease || elapsed > r.Duration+20000 || (!c.stopAt.IsZero() && now.Sub(c.stopAt) > 2*Lease) || r.State == "pending" && elapsed > 14000 {
		c.finish("expired", "gateway completion not confirmed; check local recovery", now)
	}
}

// Hello is sent only on the dedicated mutually authenticated listener.
type Hello struct {
	BurstModel string                `json:"-"`
	Control    *ControlTiming        `json:"-"`
	Management *Management           `json:"management,omitempty"`
	Session    string                `json:"session"`
	Enabled    bool                  `json:"enabled"`
	Ports      []Port                `json:"ports"`
	Readings   []physmetrics.Reading `json:"readings"`
	RunID      string                `json:"runId,omitempty"`
	Progress
	Confirmed []int `json:"confirmedMs,omitempty"`
}
type Work struct {
	Move     *physnet.Move `json:"move,omitempty"`
	Policy   string        `json:"policy,omitempty"`
	ID       string        `json:"id"`
	Target   string        `json:"target"`
	Client   string        `json:"client"`
	Duration int           `json:"durationMs"`
	Steps    []Step        `json:"steps"`
}
type Directive struct {
	Configure *Configuration `json:"configure,omitempty"`
	LeaseID   string         `json:"leaseId,omitempty"`
	Start     *Work          `json:"start,omitempty"`
	Ack       string         `json:"ack,omitempty"`
}

func (h Hello) check() error {
	if err := h.Management.validate(); err != nil {
		return err
	}
	if !reportName.MatchString(h.Session) || len(h.Ports) > 8 || len(h.Readings) > 16 || len(h.Confirmed) > MaxSteps || len(h.Error) > 512 {
		return errors.New("invalid gateway telemetry")
	}
	if h.RunID != "" && !reportName.MatchString(h.RunID) {
		return errors.New("invalid run ID")
	}
	ids := map[string]bool{}
	for _, p := range h.Ports {
		prefix, err := netip.ParsePrefix(p.Subnet)
		if p.VLAN < 0 || p.VLAN > 4094 || err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() || prefix.Masked() != prefix || prefix.Bits() < 16 || prefix.Bits() > 30 || !portID.MatchString(p.ID) || ids[p.ID] {
			return errors.New("invalid gateway port")
		}
		ids[p.ID] = true
	}
	for _, m := range h.Readings {
		for _, station := range m.Stations {
			if !stationName.MatchString(station.ID) {
				return errors.New("unrecognized station alias")
			}
		}
		if (m.Kind != "wifi" && m.Kind != "switch") || (m.Status != "ok" && m.Status != "unavailable") || !ids[m.Port] || len(m.Stations) > 128 {
			return errors.New("invalid equipment sample")
		}
	}
	return nil
}
func (c *Controller) Sync(h Hello) (Directive, error) {
	var d Directive
	if err := h.check(); err != nil {
		return d, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.agent.Configured {
		return d, errors.New("gateway listener disabled")
	}
	now := time.Now()
	c.advance(now)
	if c.session != "" && c.session != h.Session && now.Sub(c.last) < Lease {
		return d, errors.New("another gateway controls this enrollment")
	}
	if c.session != h.Session {
		c.stopCall()
	}
	if c.session != h.Session && c.active != nil && c.active.Live {
		c.finish("expired", "gateway restarted", now)
	}
	if c.session != h.Session || now.Sub(c.last) > Lease {
		c.recent = nil
	}
	c.session = h.Session
	c.last = now
	if h.Ports == nil {
		h.Ports = []Port{}
	}
	if h.Readings == nil {
		h.Readings = []physmetrics.Reading{}
	}
	c.agent = Agent{
		Configured: true, Enabled: h.Enabled, Online: true, LastSeen: now.UnixMilli(),
		Ports: h.Ports, Readings: h.Readings, Control: h.Control, BurstModel: h.BurstModel,
	}
	c.management = h.Management
	if c.deployments.Pending != nil && now.Before(c.dispatch.until) {
		if err := c.configure(now, h, &d); err != nil {
			return Directive{}, err
		}
	}
	for len(c.recent) > 0 && (len(c.recent) >= 61 || c.recent[0].At < now.Add(-time.Minute).UnixMilli()) {
		c.recent = c.recent[1:]
	}
	c.recent = append(c.recent, TrafficPoint{At: now.UnixMilli(), Ports: slices.Clone(h.Ports)})
	end := h.State == "stopped" || h.State == "completed" || h.State == "failed" || h.State == "expired"
	if end {
		d.Ack = h.RunID
	}
	r := c.active
	if r == nil || !r.Live || r.Finished != 0 || r.State == "recovering" {
		return d, nil
	}
	if h.RunID == "" {
		if c.sent {
			c.finish("failed", "gateway did not accept the command", now)
		} else if h.Enabled {
			if r.VirtualStart != nil && r.Move == nil && (!c.mediaReady(now) || c.bench.status.Call != r.VirtualStart.Call || c.bench.status.Until-now.UnixMilli() < int64(r.Duration)) {
				c.finish("failed", "virtual media became unavailable before dispatch", now)
				return d, nil
			}
			if port, ok := findPort(h.Ports, r.Target); !ok || !port.Up || port.Subnet != r.Subnet || r.Policy != c.management.fingerprint() || c.authorization(r.Target, r.Client, r.Duration) != nil {
				c.finish("failed", "gateway configuration or ports changed", now)
				return d, nil
			}
			for _, step := range r.Steps {
				if step.Up.Burst > 1 || step.Down.Burst > 1 {
					r.BurstModel = h.BurstModel
					break
				}
			}
			d.Start = &Work{Move: r.Move, Policy: r.Policy, ID: r.ID, Target: r.Target, Client: r.Client, Duration: r.Duration, Steps: r.Steps}
			d.LeaseID = r.ID
			c.sent = true
		}
		return d, nil
	}
	if h.RunID != r.ID || !c.sent {
		return d, nil
	}
	total := len(r.Steps)
	if r.Move != nil {
		total = 1
	}
	if h.Applied < 0 || h.Applied > total || h.Elapsed < 0 || len(h.Confirmed) != h.Applied || (!end && h.State != "running" && h.State != "pending") {
		return Directive{}, fmt.Errorf("invalid gateway progress")
	}
	if r.State == "pending" && h.State == "running" {
		r.Started = now.UnixMilli() - int64(h.Elapsed)
	}
	r.Progress = h.Progress
	r.Confirmed = h.Confirmed
	if len(r.Samples) < 330 {
		s := Sample{At: now.UnixMilli(), Progress: h.Progress, Virtual: c.callStatus(now), Control: h.Control}
		for i, p := range h.Ports {
			if p.ID == r.Target {
				s.Port = &h.Ports[i]
			}
		}
		for _, m := range h.Readings {
			if m.Port == r.Target {
				s.Readings = append(s.Readings, m)
			}
		}
		r.Samples = append(r.Samples, s)
	}
	if end {
		// Acknowledge cleanup now. Never renew the network lease to wait
		// for a later RTP sample from a phone that just came back online.
		if h.State == "completed" && r.VirtualStart != nil && c.bench != nil && c.bench.status.Call == r.VirtualStart.Call {
			r.State = "recovering"
			r.Recovery = &MediaRecovery{RemovedAt: now.UnixMilli()}
			return d, nil
		}
		c.finish(h.State, h.Error, now)
		return d, nil
	}
	if c.stopAt.IsZero() && h.Enabled && r.Policy == c.management.fingerprint() && c.policyReady() {
		d.LeaseID = r.ID
	} else {
		r.State = "stopping"
	}
	return d, nil
}
