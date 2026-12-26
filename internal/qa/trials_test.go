package qa

import (
	"os"
	"slices"
	"testing"
	"time"

	"lk-network-lab/internal/devicevpn"
	"lk-network-lab/internal/replay"
	"lk-network-lab/internal/scenario"
)

func TestConditionReportAndReplay(t *testing.T) {
	s := portal(t)
	key := operator(t, s)
	p := s.paths
	attach := func(user string) string {
		id, _, err := p.join(Seat{ID: user, Mode: "vpn", Room: "qa-room", Role: "duplex", Expires: time.Now().Unix() + 600})
		if err != nil {
			t.Fatal(err)
		}
		for _, up := range []bool{true, false} {
			p.route(devicevpn.Packet{User: user, Media: true, Up: up, Size: 900, Deliver: func() {}})
		}
		return id
	}
	a, b := attach("alice"), attach("bob")
	req(t, s, op, key, "/qa/control", Injection{Name: "media", Join: a, Seconds: 30, Down: scenario.Profile{Rate: -1}}, 200)
	list := p.book.list()
	if len(list) != 1 || list[0].Reason != "active" {
		t.Fatal(list)
	}
	repeat := map[string]string{"joinId": b, "repeat": list[0].ID}
	req(t, s, op, key, "/qa/control", repeat, 409)
	req(t, s, client, "", "/qa/trial?id="+list[0].ID, nil, 403)
	req(t, s, op, key, "/qa/trial?id=../../accounts", nil, 404)
	p.route(devicevpn.Packet{User: "alice", Media: true, Size: 900, Deliver: func() {}})
	req(t, s, op, key, "/qa/control", Injection{Name: "clean", Join: a}, 200)
	r := body[trial](t, req(t, s, op, key, "/qa/trial?id="+list[0].ID, nil, 200))
	if r.Reason != "restored" || r.Down.Blocked != 1 || r.Up.Packets != 0 || r.Down.Bytes != 900 || !slices.Equal(r.Planned, []int{0}) || len(r.Applied) != 1 || r.Recipe.Down.Rate != 0 || r.Recipe.Join != "" {
		t.Fatal(r)
	}
	req(t, s, op, key, "/qa/control", repeat, 200)
	if p.list("alice")[0].Name != "clean" || p.list("bob")[0].Name != "media" {
		t.Fatal("wrong replay target")
	}
	p.leave("bob", b)
	book, err := openTrials(s.cfg.State)
	if err != nil {
		t.Fatal(err)
	}
	if h := book.list(); len(h) != 2 || !slices.ContainsFunc(h, func(x trialSummary) bool { return x.User == "bob" && x.Reason == "left" }) {
		t.Fatal(h)
	}
}

func TestSharedExpiryWhenLastGroupUserLeaves(t *testing.T) {
	s := portal(t)
	p := s.paths
	a := Seat{ID: "a", Mode: "direct", Room: "qa-room", Expires: time.Now().Unix() + 120}
	if _, _, err := p.join(a); err != nil {
		t.Fatal(err)
	}
	a.ID = "b"
	id, _, err := p.join(a)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	c := p.links[id]
	c.seat.Mode = "group"
	c.branch.fabric.ResetPeer(c.peer, c.link, []string{c.link, "branch"})
	c.branch.shared = &effect{name: "signal", end: time.Now().Add(time.Minute)}
	c.branch.fabric.Apply(scenario.Change{Link: "branch", Signal: scenario.Bool(true)})
	p.remove(c)
	b := p.branches["qa-room"]
	b.fabric.ResetPeer(c.peer, c.link, []string{c.link, "branch"})
	clean := b.shared == nil && !b.fabric.SignalBlocked(c.peer)
	p.mu.Unlock()
	if !clean {
		t.Fatal("next group inherited a stale condition")
	}
}

func TestConditionRecoveryAfterRestart(t *testing.T) {
	dir := t.TempDir()
	h, err := openTrials(dir)
	if err != nil {
		t.Fatal(err)
	}
	x := trial{trialSummary: trialSummary{ID: "test", Reason: "active"}}
	if err = h.save(x); err != nil {
		t.Fatal(err)
	}
	recovered, err := openTrials(dir)
	if err != nil {
		t.Fatal(err)
	}
	x, err = recovered.get("test")
	if err != nil || x.Reason != "interrupted" || x.End != 0 {
		t.Fatal(x, err)
	}
	if _, err = os.Stat(recovered.path("test")); err != nil {
		t.Fatal(err)
	}
}
func TestDerivedHandoffPreservesActiveShaping(t *testing.T) {
	trace := replay.Trace{Format: "lk-trace-v1", Duration: 5000, Rows: make([]replay.Point, 3)}
	trace.Rows[0].Kind = "network"
	trace.Rows[0].Reason = "wifi"
	trace.Rows[1].Kind = "network"
	trace.Rows[1].Reason = "cellular"
	trace.Rows[1].At = 1100
	x := &trace.Rows[2]
	x.Kind = "sample"
	x.Origin = "client"
	x.Dir = "down"
	x.At = 3000
	x.Duration = 3000
	x.RTT = 120
	x.Packets = 12
	plan, err := replay.Derive(trace, replay.Options{Handoffs: true})
	if err != nil {
		t.Fatal(err)
	}
	events, err := viewerTimeline(plan)
	if err != nil || !slices.ContainsFunc(events, func(d scenario.Change) bool {
		return d.Rebind && d.At == plan.Reference.Lead+1100 && d.Down != nil && d.Down.Delay == 60
	}) {
		t.Fatal(events, err)
	}
}
