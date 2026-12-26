package qa

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"lk-network-lab/internal/devicevpn"
	"lk-network-lab/internal/network"
	"lk-network-lab/internal/scenario"
)

const seatsPerRoom = 32

type paths struct {
	book     *trialBook
	mu       sync.Mutex
	vpn      *devicevpn.Gateway
	devices  sync.Map
	bind     net.IP
	port     int
	links    map[string]*call
	branches map[string]*branch
	log      func(string, string, string)
}
type branch struct {
	fabric *network.Fabric
	slots  [seatsPerRoom]bool
	shared *effect
}
type call struct {
	mediaMu            sync.RWMutex
	retired            bool
	seat               Seat
	upMedia, downMedia atomic.Int64
	viaTCP             atomic.Bool
	id                 string
	slot               int
	branch             *branch
	peer, link         string
	relay              *network.Relay
	open               map[uint64]context.CancelFunc
	serial             uint64
	effect             *effect
	last               time.Time
}
type effect struct {
	record           *trial
	baseUp, baseDown network.Counters
	name             string
	start, end       time.Time
	offline, signal  bool
	index            int
	changes          []scenario.Change
	rebound          int
}
type Status struct {
	User         string           `json:"user"`
	Join         string           `json:"joinId"`
	Mode         string           `json:"mode"`
	Name         string           `json:"network"`
	Ends         int64            `json:"ends,omitempty"`
	Blocked      bool             `json:"signalBlocked"`
	Up           network.Counters `json:"up"`
	Down         network.Counters `json:"down"`
	Shared       network.Counters `json:"sharedDown"`
	Connected    bool             `json:"signaling"`
	Transport    string           `json:"transport,omitempty"`
	PathVerified bool             `json:"verified"`
	Applied      int              `json:"applied"`
	Rebound      int              `json:"rebound,omitempty"`
}
type Injection struct {
	Join    string           `json:"joinId"`
	Name    string           `json:"name"`
	Seconds int              `json:"seconds"`
	Up      scenario.Profile `json:"up"`
	Down    scenario.Profile `json:"down"`
	Signal  bool             `json:"signal"`
	Shared  bool             `json:"shared"`
	Rebind  bool             `json:"rebind"`
}

func newPaths(ip net.IP, port int, log func(string, string, string)) *paths {
	return &paths{bind: ip, port: port, links: map[string]*call{}, branches: map[string]*branch{}, log: log}
}
func newBranch() *branch {
	plan := scenario.Plan{Seed: 42, Links: []scenario.Link{{ID: "branch"}}}
	for i := range seatsPerRoom {
		id := fmt.Sprint("p", i)
		link := fmt.Sprint("c", i)
		plan.Peers = append(plan.Peers, scenario.Peer{ID: id, Path: []string{link}})
		plan.Links = append(plan.Links, scenario.Link{ID: link})
	}
	f := network.New(plan)
	f.Start(plan)
	return &branch{fabric: f}
}
func (m *paths) join(a Seat) (string, map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.links {
		if c.seat.ID == a.ID {
			m.remove(c)
		}
	}
	if len(m.links) >= 96 {
		return "", nil, errFull
	}
	b := m.branches[a.Room]
	if b == nil {
		b = newBranch()
		m.branches[a.Room] = b
	}
	for i, used := range b.slots {
		if used {
			continue
		}
		c := &call{seat: a, id: "j" + random(16), peer: fmt.Sprint("p", i), link: fmt.Sprint("c", i), slot: i, branch: b, open: map[uint64]context.CancelFunc{}, last: time.Now()}
		path := []string{c.link}
		if a.Mode == "group" {
			path = append(path, "branch")
		}
		b.fabric.ResetPeer(c.peer, c.link, path)
		var ice map[string]string
		if a.Mode == "relay" || a.Mode == "group" {
			p := scenario.Plan{Peers: []scenario.Peer{{ID: c.peer}}}
			r, err := network.NewBoundRelay(p, b.fabric, m.bind, m.port)
			if err != nil {
				m.remove(c)
				return "", nil, errors.New("relay unavailable")
			}
			c.relay = r
			ice = r.ICE(c.peer)
		}
		if a.Mode == "vpn" {
			m.devices.Store(a.ID, c)
		}
		b.slots[i] = true
		m.links[c.id] = c
		return c.id, ice, nil
	}
	return "", nil, errFull
}
func (m *paths) route(p devicevpn.Packet) {
	raw, ok := m.devices.Load(p.User)
	if !ok {
		return
	}
	c := raw.(*call)
	c.mediaMu.RLock()
	defer c.mediaMu.RUnlock()
	if c.retired {
		return
	}
	dir := "down"
	if p.Up {
		dir = "up"
	}
	if p.Media {
		if p.Up {
			c.upMedia.Store(time.Now().UnixMilli())
		} else {
			c.downMedia.Store(time.Now().UnixMilli())
		}
		if p.TCP {
			c.viaTCP.Store(true)
		}
	}
	c.branch.fabric.Send(c.peer, dir, p.Size, p.Deliver)
}
func (m *paths) remove(c *call) {
	if c.effect != nil {
		m.restore(c, false, "left")
	}
	if c.seat.Mode == "group" && c.branch.shared != nil {
		last := true
		for _, x := range m.links {
			if x != c && x.branch == c.branch && x.seat.Mode == "group" {
				last = false
				break
			}
		}
		if last {
			m.restore(c, true, "left")
		}
	}
	if c.seat.Mode == "vpn" {
		m.devices.Delete(c.seat.ID)
		c.mediaMu.Lock()
		c.retired = true
		c.mediaMu.Unlock()
		if m.vpn != nil {
			m.vpn.Disconnect(c.seat.ID)
		}
	}
	for _, cancel := range c.open {
		cancel()
	}
	if c.relay != nil {
		c.relay.Close()
	}
	b := c.branch
	b.slots[c.slot] = false
	delete(m.links, c.id)
	b.fabric.ResetPeer(c.peer, c.link, []string{c.link})
	for _, used := range b.slots {
		if used {
			return
		}
	}
	b.fabric.Close()
	delete(m.branches, c.seat.Room)
}
func (m *paths) leave(user, join string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.links {
		if c.seat.ID == user && (join == "" || join == c.id) {
			m.remove(c)
		}
	}
}
func (m *paths) openSignal(ctx context.Context, join string) (context.Context, func(), bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.links[join]
	if c == nil || !c.seat.active() || len(c.open) >= 6 || c.branch.fabric.SignalBlocked(c.peer) {
		return nil, nil, false
	}
	c.last = time.Now()
	c.serial++
	n := c.serial
	ctx, cancel := context.WithCancel(ctx)
	c.open[n] = cancel
	return ctx, func() { cancel(); m.mu.Lock(); defer m.mu.Unlock(); delete(c.open, n); c.last = time.Now() }, true
}
func (m *paths) owner(join, user string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.links[join]
	return c != nil && c.seat.ID == user && c.seat.active()
}
func (m *paths) offline(join string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.links[join]
	return c != nil && c.effect != nil && c.effect.offline
}
func (c *call) status() Status {
	b := c.branch
	st := Status{Join: c.id, User: c.seat.ID, Mode: c.seat.Mode, Name: "clean", Connected: len(c.open) > 0, Blocked: b.fabric.SignalBlocked(c.peer)}
	snap := b.fabric.Snapshot(false)
	st.Up = snap.Links[c.link+"/up"]
	st.Down = snap.Links[c.link+"/down"]
	st.PathVerified = c.relay != nil && c.relay.Verified(c.peer, c.seat.Role != "subscriber", c.seat.Role != "publisher")
	if c.seat.Mode == "vpn" {
		recent := time.Now().Add(-10 * time.Second).UnixMilli()
		st.PathVerified = st.Up.Packets > 0 && st.Down.Packets > 0 && (c.seat.Role == "subscriber" || c.upMedia.Load() > recent) && (c.seat.Role == "publisher" || c.downMedia.Load() > recent)
		st.Transport = "WireGuard UDP"
		if c.viaTCP.Load() {
			st.Transport = "WireGuard TCP"
		}
	}
	e := c.effect
	if c.seat.Mode == "group" {
		st.Shared = snap.Links["branch/down"]
		if e == nil {
			e = b.shared
		}
	}
	if e != nil {
		st.Name = e.name
		st.Ends = e.end.UnixMilli()
		st.Applied = e.index
		st.Rebound = e.rebound
	}
	return st
}
func (m *paths) list(user string) []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []Status{}
	for _, c := range m.links {
		if user == "" || user == c.seat.ID {
			if user != "" {
				c.last = time.Now()
			}
			list = append(list, c.status())
		}
	}
	return list
}

func profile(q Injection, admin bool) (scenario.Change, bool, error) {
	down, up := scenario.Profile{}, scenario.Profile{}
	signal, offline, rebind := false, false, false
	switch q.Name {
	case "delay":
		down = scenario.Profile{Delay: 120, Jitter: 30}
		up = scenario.Profile{Delay: 65, Jitter: 20}
	case "loss":
		down = scenario.Profile{Loss: 8, Burst: 3, Jitter: 12, Delay: 40}
	case "reorder":
		down = scenario.Profile{Reorder: 16, Delay: 45, Jitter: 5}
	case "limited":
		down = scenario.Profile{Rate: 360, Queue: 180, Delay: 35}
	case "media":
		down.Block = true
	case "signal":
		signal = true
	case "offline":
		up.Block = true
		down.Block = true
		signal = true
		offline = true
	case "switch":
		rebind = true
	case "custom", "slots":
		if q.Name == "slots" && q.Up.Opportunities == nil && q.Down.Opportunities == nil {
			return scenario.Change{}, false, errInvalid
		}
		if q.Up.Opportunities != nil && q.Down.Opportunities != nil && len(q.Up.Opportunities.Times)+len(q.Down.Opportunities.Times) > scenario.MaxOpportunities {
			return scenario.Change{}, false, errInvalid
		}
		if !admin || !q.Up.Valid() || !q.Down.Valid() {
			return scenario.Change{}, false, errInvalid
		}
		up = q.Up
		down = q.Down
		signal = q.Signal
		rebind = q.Rebind
	default:
		return scenario.Change{}, false, errInvalid
	}
	return scenario.Change{Up: &up, Down: &down, Signal: &signal, Rebind: rebind}, offline, nil
}
func (m *paths) inject(q Injection, a Seat, admin bool, plan *scenario.Plan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.links[q.Join]
	if c == nil || !c.seat.active() || !admin && c.seat.ID != a.ID {
		return errDenied
	}
	if q.Shared && (!admin || c.seat.Mode != "group" || plan != nil) {
		return errDenied
	}
	if q.Name == "clean" && plan == nil {
		m.restore(c, q.Shared, "restored")
		return nil
	}
	if !c.status().PathVerified {
		return errors.New("recent controlled media in the assigned directions is required before injection")
	}
	if q.Shared {
		for _, x := range m.links {
			if x.branch == c.branch && x.seat.Mode == "group" && !x.status().PathVerified {
				return errors.New("verify media for every participant on the shared branch first")
			}
		}
	}
	e := &effect{name: q.Name, start: time.Now()}
	if plan != nil {
		if !admin || plan.Validate() != nil {
			return errInvalid
		}
		e.name = "replay"
		e.end = e.start.Add(time.Duration(plan.Duration) * time.Millisecond)
		// Derived traces have one affected path. Collapse handoffs only after
		// selecting the active link, preserving direction and rebinding markers.
		var err error
		e.changes, err = viewerTimeline(*plan)
		if err != nil {
			return err
		}
	} else {
		if q.Seconds < 1 || q.Seconds > 300 || !admin && q.Seconds > 60 {
			return errInvalid
		}
		change, offline, err := profile(q, admin)
		if err != nil {
			return err
		}
		if q.Shared && (offline || change.Rebind) {
			return errInvalid
		}
		e.changes = []scenario.Change{change}
		e.offline = offline
		e.end = e.start.Add(time.Duration(q.Seconds) * time.Second)
	}
	if err := m.beginTrial(c, e, q, plan, admin); err != nil {
		return err
	}
	m.restore(c, q.Shared, "replaced")
	// Start the media clock after persistence so an fsync cannot shorten a step.
	e.start = time.Now()
	e.end = e.start.Add(time.Duration(e.record.Duration) * time.Millisecond)
	e.record.Started = e.start.UnixMilli()
	e.baseUp, e.baseDown = c.counters(q.Shared)
	if q.Shared {
		c.branch.shared = e
	} else {
		c.effect = e
	}
	return m.apply(c, q.Shared, time.Now())
}
func viewerTimeline(p scenario.Plan) ([]scenario.Change, error) {
	links := map[string]scenario.Link{}
	path := ""
	for _, l := range p.Links {
		links[l.ID] = l
	}
	// Derived handoffs use an unshaped access type followed by the same
	// shaped "access" link. The QA relay represents that final lane and
	// changes its UDP binding on every access-type transition.
	lane := func(route []string) string {
		if len(route) == 1 {
			return route[0]
		}
		if len(route) == 2 && route[1] == "access" && (route[0] == "wifi" || route[0] == "cellular") {
			first := links[route[0]]
			if first.Up == (scenario.Profile{}) && first.Down == (scenario.Profile{}) && !first.Signal {
				return "access"
			}
		}
		return ""
	}
	for _, u := range p.Peers {
		if u.ID == "viewer" {
			path = lane(u.Path)
		}
	}
	if path == "" {
		return nil, errors.New("select a derived viewer trace")
	}
	set := func(at int, rebind bool) scenario.Change {
		l := links[path]
		return scenario.Change{At: at, Up: &l.Up, Down: &l.Down, Signal: scenario.Bool(l.Signal), Rebind: rebind}
	}
	changes := []scenario.Change{set(0, false)}
	for _, d := range p.Timeline {
		if d.Link != "" {
			l := links[d.Link]
			if d.Up != nil {
				l.Up = *d.Up
			}
			if d.Down != nil {
				l.Down = *d.Down
			}
			if d.Signal != nil {
				l.Signal = *d.Signal
			}
			links[d.Link] = l
			if d.Link != path {
				continue
			}
		} else {
			if d.Peer != "viewer" || d.Action != "" {
				return nil, errInvalid
			}
			if len(d.Path) > 0 {
				path = lane(d.Path)
				if path == "" {
					return nil, errInvalid
				}
			}
		}
		changes = append(changes, set(d.At, d.Rebind))
	}
	return changes, nil
}
func (m *paths) restore(c *call, shared bool, reason string) {
	e := c.effect
	if shared {
		e = c.branch.shared
	}
	link := c.link
	if shared {
		link = "branch"
		c.branch.shared = nil
	} else {
		c.effect = nil
	}
	if e != nil {
		c.branch.fabric.RestoreLink(link)
	}
	m.finishTrial(c, e, reason)
}
func (m *paths) apply(c *call, shared bool, now time.Time) error {
	e, link := c.effect, c.link
	if shared {
		e = c.branch.shared
		link = "branch"
	}
	if e == nil {
		return nil
	}
	if !now.Before(e.end) {
		m.restore(c, shared, "expired")
		return nil
	}
	for e.index < len(e.changes) && int64(e.changes[e.index].At) <= now.Sub(e.start).Milliseconds() {
		d := e.changes[e.index]
		d.Link = link
		if d.Rebind {
			var n int
			var err error
			if c.relay != nil {
				n, err = c.relay.Rebind(c.peer)
			} else if c.seat.Mode == "vpn" && m.vpn != nil && !c.viaTCP.Load() {
				n = m.vpn.Disconnect(c.seat.ID)
				if n == 0 {
					err = errors.New("no live tunnel flow")
				}
			} else {
				err = errors.New("a UDP media flow is required for rebinding")
			}
			if err != nil {
				m.restore(c, shared, "failed")
				return err
			}
			c.branch.fabric.Apply(scenario.Change{Peer: c.peer, Rebind: true})
			e.rebound += n
		}
		c.branch.fabric.Apply(d)
		if e.record != nil {
			e.record.Applied = append(e.record.Applied, time.Since(e.start).Milliseconds())
		}
		e.index++
		if d.Signal != nil && *d.Signal {
			for _, x := range m.links {
				if x.branch == c.branch && x.branch.fabric.SignalBlocked(x.peer) {
					for _, cancel := range x.open {
						cancel()
					}
				}
			}
		}
	}
	return nil
}
func (m *paths) run(ctx context.Context) {
	t := time.NewTicker(25 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			for _, c := range m.links {
				m.remove(c)
			}
			m.mu.Unlock()
			return
		case now := <-t.C:
			m.mu.Lock()
			for _, c := range m.links {
				if !c.seat.active() || len(c.open) == 0 && now.Sub(c.last) > 6*time.Minute {
					m.remove(c)
					continue
				}
				if err := m.apply(c, false, now); err != nil {
					m.log("system", "path-restore", c.id)
				}
				if c.seat.Mode == "group" {
					_ = m.apply(c, true, now)
				}
			}
			m.mu.Unlock()
		}
	}
}
