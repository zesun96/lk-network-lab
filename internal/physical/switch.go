package physical

import (
	"context"
	"errors"
	"slices"
	"time"

	"lk-network-lab/internal/physnet"
)

// A port move is a separate, temporary experiment. Publishing a media
// policy never retags a switch port or changes a subscriber's subnet.
type MoveRequest struct {
	Revision    uint64 `json:"revision"`
	From        string `json:"from"`
	To          string `json:"to"`
	Duration    int    `json:"durationMs"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Confirm     bool   `json:"confirm,omitempty"`
	Live        bool   `json:"live,omitempty"`
}

type MovePreview struct {
	Move        physnet.Move `json:"move"`
	Clients     []Client     `json:"clients"`
	Duration    int          `json:"durationMs"`
	Fingerprint string       `json:"fingerprint"`
	Blocked     string       `json:"blocked,omitempty"`
}

func (m *Management) authorizeMove(v physnet.Move, ms int) error {
	if m == nil || m.Applied == nil || !slices.ContainsFunc(m.Access, func(a physnet.Access) bool { return a.Allows(v) }) {
		return errors.New("this gateway does not allow that switch operation")
	}
	for _, id := range []string{v.From, v.To} {
		if err := m.Applied.authorize(id, "", ms); err != nil {
			return err
		}
		for _, r := range m.Applied.Rules {
			if r.Port != id {
				continue
			}
			if r.Switch != v.Device || id == v.From && (r.Socket != v.Port || r.VLAN != v.OldVLAN) || id == v.To && r.VLAN != v.NewVLAN {
				return errors.New("switch binding differs from the applied policy")
			}
		}
	}
	return nil
}

func (c *Controller) previewMove(q MoveRequest, now time.Time) (MovePreview, error) {
	var p MovePreview
	if c.closed || c.topology.Revision != q.Revision || q.Duration < 3000 || q.Duration > 300000 {
		return p, errors.New("check the design revision and the 3 to 300 second duration")
	}
	d := DesignFrom(c.topology)
	l, err := Analyze(d)
	if err != nil {
		return p, err
	}
	var src, dst Path
	for _, path := range l.Paths {
		if path.Link == q.From {
			src = path
		}
		if path.Link == q.To {
			dst = path
		}
	}
	up, _ := d.Network.lookup(src.To)
	if !src.Ready || !dst.Ready || src.To != dst.To || up.Kind != "switch" || src.Port == "" || dst.Port == "" ||
		src.VLAN == 0 || dst.VLAN == 0 || src.VLAN == dst.VLAN {
		return p, errors.New("choose two different VLANs with labeled ports on the same switch")
	}
	p.Move = physnet.Move{Device: src.To, Port: src.Port, From: q.From, To: q.To, OldVLAN: src.VLAN, NewVLAN: dst.VLAN}
	p.Duration = q.Duration
	p.Clients = src.Clients
	switch {
	case !c.agent.Enabled || now.Sub(c.last) >= Lease:
		p.Blocked = "gateway is unavailable or read-only"
	case c.management == nil || !c.policyReady():
		p.Blocked = "deploy the current device configuration before live tests"
	case src.Scope != "all" || dst.Scope != "all":
		p.Blocked = "both segments must allow the entire link"
	default:
		if err := c.management.authorizeMove(p.Move, q.Duration); err != nil {
			p.Blocked = err.Error()
		}
	}
	p.Fingerprint = digest([]any{d, p.Move, p.Duration, c.session, c.management.fingerprint(), p.Blocked})
	return p, nil
}

func (c *Controller) PreviewMove(q MoveRequest) (MovePreview, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.previewMove(q, time.Now())
}

func (c *Controller) StartMove(q MoveRequest) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.active != nil || c.deployments.Pending != nil {
		return Run{}, errors.New("another physical run is active or stopping")
	}
	p, err := c.previewMove(q, now)
	if err != nil {
		return Run{}, err
	}
	if q.Fingerprint != p.Fingerprint || q.Live && !q.Confirm {
		return Run{}, errors.New("preview and confirm the VLAN change")
	}
	if q.Live && p.Blocked != "" {
		return Run{}, errors.New(p.Blocked)
	}
	r := &Report{
		Run: Run{Move: &p.Move, Mapping: Mapping{Revision: q.Revision, Target: q.From}, Live: q.Live,
			Name: "Temporary VLAN change", Duration: q.Duration, Started: now.UnixMilli(), Fingerprint: q.Fingerprint},
		Topology: c.topology, Warnings: []string{"All devices on this access port may lose connectivity."}, Steps: []Step{}, Samples: []Sample{}, Confirmed: []int{},
	}
	if q.Live {
		port, _ := findPort(c.agent.Ports, q.From)
		r.Subnet = port.Subnet
	}
	return c.startReport(r, now)
}

func (x *execution) movePort(ctx context.Context, e shaper, w Work) error {
	b, ok := e.(interface {
		Move(context.Context, physnet.Move) error
		VerifyMove(context.Context) error
	})
	if !ok || w.Duration < 3000 || w.Duration > 300000 {
		return errors.New("invalid switch experiment")
	}
	start := time.Now()
	deadline := start.Add(time.Duration(w.Duration) * time.Millisecond)
	bounded, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := b.Move(bounded, *w.Move); err != nil {
		return err
	}
	x.mu.Lock()
	x.progress.State = "running"
	x.progress.Applied = 1
	x.confirmed = []int{int(time.Since(start).Milliseconds())}
	x.mu.Unlock()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-bounded.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			x.mu.Lock()
			x.progress.Elapsed = w.Duration
			x.mu.Unlock()
			return nil
		case <-t.C:
			if err := b.VerifyMove(bounded); err != nil {
				if bounded.Err() != nil {
					continue
				}
				return err
			}
			x.mu.Lock()
			x.progress.Elapsed = min(w.Duration, int(time.Since(start).Milliseconds()))
			x.mu.Unlock()
		}
	}
}
