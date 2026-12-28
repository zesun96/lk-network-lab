package physical

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
	"lk-network-lab/internal/scenario"
)

func openTest(t *testing.T, dir string) *Controller {
	t.Helper()
	c, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func requestFor(t *testing.T, top Topology, live bool) Request {
	t.Helper()
	q := Request{Mapping: Mapping{Target: "a", Direction: "both", Link: "wifi", Revision: top.Revision}, Plan: scenario.Presets()[0], Live: live}
	if live {
		q.ExpectedSubnet = "10.61.10.0/24"
	}
	p, err := Compile(top, q)
	if err != nil || len(p.Steps) != 4 || p.Steps[1].At != 4000 || p.Steps[1].Down.Delay != 65 || p.Steps[1].Down.Loss != 3 || p.Steps[3].Down != (scenario.Profile{}) {
		t.Fatalf("unexpected compilation: %v %+v", err, p)
	}
	q.Fingerprint = p.Fingerprint
	return q
}
func TestInventoryAndPreview(t *testing.T) {
	dir := t.TempDir()
	c := openTest(t, dir)
	top := c.Status().Topology
	q := requestFor(t, top, false)
	bad := top
	bad.Links = []Link{top.Links[0], top.Links[0]}
	if _, err := c.Update(bad); err == nil {
		t.Fatal("duplicate ID")
	}
	top.Gateway = "Gateway 2"
	next, err := c.Update(top)
	if err != nil || next.Revision != 2 {
		t.Fatal(err)
	}
	if _, err := c.Update(top); err == nil {
		t.Fatal("ignored conflict")
	}
	if _, err := c.Start(q); err == nil {
		t.Fatal("stale preview")
	}
	q = requestFor(t, next, false)
	q.Plan.Seed++
	if _, err := c.Start(q); err == nil {
		t.Fatal("changed plan")
	}
	q.Plan.Seed--
	q.Direction = "up"
	p, err := Compile(next, q)
	if err != nil || len(p.Steps) != 1 || p.Steps[0].Down.Loss != 0 {
		t.Fatal("wrong direction")
	}
	q.Direction = "both"
	first, err := c.Start(q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Start(q); err == nil {
		t.Fatal("overlapping runs")
	}
	if _, err = c.Update(next); err == nil {
		t.Fatal("changed active mapping")
	}
	if err = c.Stop("other"); err == nil {
		t.Fatal("incorrect ID")
	}
	if err = c.Stop(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Report("../topology"); err == nil {
		t.Fatal("invalid filename accepted")
	}
	c.Close()
	restart := openTest(t, dir)
	st := restart.Status()
	if st.Active != nil || st.Topology.Gateway != "Gateway 2" || len(st.History) != 1 || st.History[0].State != "stopped" || st.History[0].Live {
		t.Fatal("lost saved records")
	}
	if _, err = restart.Start(requestFor(t, next, true)); err == nil {
		t.Fatal("live run without hardware")
	}
}
func hello() Hello {
	return Hello{Session: "abc123abc123abc123abc123", Enabled: true, Ports: []Port{{ID: "a", Up: true, Subnet: "10.61.10.0/24"}}}
}

func TestControllerPortHistory(t *testing.T) {
	c := openTest(t, t.TempDir())
	h := hello()
	for i := 0; i < 70; i++ {
		h.Ports[0].Rx = uint64(i)
		if _, err := c.Sync(h); err != nil {
			t.Fatal(err)
		}
	}
	st := c.Status()
	if len(st.Recent) != 61 || st.Recent[0].Ports[0].Rx != 9 || st.Recent[60].Ports[0].Rx != 69 {
		t.Fatal("missing samples or no bound")
	}
	if _, err := c.Update(st.Topology); err != nil || len(c.Status().Recent) != 0 {
		t.Fatal("previous topology leaked into new measurements")
	}
}

func TestSyncAndLease(t *testing.T) {
	c := openTest(t, t.TempDir())
	h := hello()
	if _, err := c.Sync(h); err != nil {
		t.Fatal(err)
	}
	q := requestFor(t, c.Status().Topology, true)
	q.ExpectedSubnet = "10.61.12.0/24"
	if _, err := c.Start(q); err == nil {
		t.Fatal("accepted mismatched subnet")
	}
	q.ExpectedSubnet = h.Ports[0].Subnet
	q.Client = "10.61.20.3"
	p, _ := Compile(c.Status().Topology, q)
	q.Fingerprint = p.Fingerprint
	if _, err := c.Start(q); err == nil {
		t.Fatal("wrong subnet")
	}
	q = requestFor(t, c.Status().Topology, true)
	r, err := c.Start(q)
	if err != nil {
		t.Fatal(err)
	}
	start, err := c.Sync(h)
	if err != nil || start.Start == nil || start.Start.ID != r.ID {
		t.Fatalf("dispatch failed: %v", err)
	}
	h.RunID = r.ID
	h.State = "running"
	h.Applied = 1
	h.Confirmed = []int{2}
	h.Readings = []physmetrics.Reading{{Port: "a", Kind: "wifi", Status: "ok", Stations: []physmetrics.Station{{ID: "raw-MAC"}}}}
	if _, err := c.Sync(h); err == nil {
		t.Fatal("accepted raw identifier")
	}
	h.Readings[0].Stations[0].ID = "sta-1234567890abcdef"
	d, err := c.Sync(h)
	if err != nil || d.Start != nil || d.LeaseID != r.ID {
		t.Fatal("duplicate or lost work")
	}
	if err = c.Stop(r.ID); err != nil {
		t.Fatal(err)
	}
	d, err = c.Sync(h)
	if err != nil || d.LeaseID != "" || c.Status().Active.State != "stopping" {
		t.Fatal("stop not transmitted")
	}
	h.State = "stopped"
	h.Up.Bytes = 111
	d, err = c.Sync(h)
	if err != nil || d.Ack != r.ID || c.Status().Active != nil {
		t.Fatal("missing terminal ack")
	}
	var report Report
	data, err := c.Report(r.ID)
	if err != nil || json.Unmarshal(data, &report) != nil || report.Up.Bytes != 111 || len(report.Samples) != 3 || report.Samples[0].Readings[0].Kind != "wifi" {
		t.Fatal("missing measurements")
	}
	if _, err = c.Start(q); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.last = time.Now().Add(-3 * Lease)
	c.mu.Unlock()
	st := c.Status()
	if st.Active != nil || st.Agent.Online || st.History[0].State != "expired" {
		t.Fatal("loss of contact")
	}
}

func paired(t *testing.T, c *Controller) *Gateway {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	dir := filepath.Join(t.TempDir(), "pair")
	if err := Pair(dir, addr, "192.168.3.147"); err != nil {
		t.Fatal(err)
	}
	if err := Pair(dir, addr, "192.168.3.147"); err == nil {
		t.Fatal("reused enrollment")
	}
	stop, err := c.Listen(t.Context(), filepath.Join(dir, "controller"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	g, err := LoadGateway(filepath.Join(dir, "gateway"), t.TempDir())
	if err != nil || g.cfg.Enabled {
		t.Fatal("expected monitoring-only defaults", err)
	}
	t.Cleanup(g.client.CloseIdleConnections)
	return g
}

func TestControlTimingAcrossGatewayAndReport(t *testing.T) {
	c := openTest(t, t.TempDir())
	g := paired(t, c)
	h := hello()
	if _, err := g.sync(t.Context(), h); err != nil || c.Status().Agent.Control != nil {
		t.Fatal("unexpected baseline before the first sync", err)
	}
	if c.Status().Agent.BurstModel != "gemodel" {
		t.Fatal("missing gateway loss model")
	}
	h.Control = &ControlTiming{Elapsed: 123}
	if _, err := g.sync(t.Context(), h); err != nil || c.Status().Agent.Control == nil || *c.Status().Agent.Control != *h.Control {
		t.Fatal("missing previous sync timing", err)
	}
	run, err := c.Start(requestFor(t, c.Status().Topology, true))
	if err != nil {
		t.Fatal(err)
	}
	if d, err := g.sync(t.Context(), h); err != nil || d.Start == nil {
		t.Fatal("no work", err)
	}
	h.Control = &ControlTiming{Elapsed: 2502, Failures: 2}
	h.RunID, h.State = run.ID, "completed"
	if d, err := g.sync(t.Context(), h); err != nil || d.Ack != run.ID {
		t.Fatal("no cleanup", err)
	}
	data, err := c.Report(run.ID)
	var report Report
	if err != nil || json.Unmarshal(data, &report) != nil || report.ControlStart == nil || report.ControlStart.Elapsed != 123 || len(report.Samples) != 1 || report.Samples[0].Control == nil || *report.Samples[0].Control != *h.Control {
		t.Fatal("control baseline or timeout sample lost")
	}
}

func TestMutualTLS(t *testing.T) {
	c := openTest(t, t.TempDir())
	g := paired(t, c)
	h := hello()
	if _, err := g.sync(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	q := requestFor(t, c.Status().Topology, true)
	r, err := c.Start(q)
	if err != nil {
		t.Fatal(err)
	}
	d, err := g.sync(t.Context(), h)
	if err != nil || d.Start == nil || d.Start.ID != r.ID {
		t.Fatal("missing work over TLS", err)
	}
	dir := filepath.Join(t.TempDir(), "other")
	if err = Pair(dir, g.cfg.Controller[8:], "192.168.3.147"); err != nil {
		t.Fatal(err)
	}
	other, err := LoadGateway(filepath.Join(dir, "gateway"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer other.client.CloseIdleConnections()
	if _, err = other.sync(t.Context(), h); err == nil {
		t.Fatal("unrelated identity was trusted")
	}
}

type probeEngine struct {
	up, down       bool
	count, cleaned int
	fail           bool
}

func (e *probeEngine) Check(context.Context, physnet.Target) error { return nil }
func (e *probeEngine) Apply(_ context.Context, _ physnet.Target, _, _ scenario.Profile) error {
	e.count++
	return nil
}
func (e *probeEngine) Stats(context.Context) (u, d physnet.Counters, err error) {
	if e.up {
		u.Packets = 10
	}
	if e.down {
		d.Packets = 12
	}
	return
}
func (e *probeEngine) Clear(context.Context) error {
	e.cleaned++
	if e.fail {
		return errors.New("test cleanup failure")
	}
	return nil
}

func TestWatchdog(t *testing.T) {
	t.Parallel()
	for _, e := range []*probeEngine{{up: true}, {down: true}, {down: true, fail: true}} {
		w := Work{ID: hello().Session, Target: "a", Duration: 3000, Steps: []Step{{Down: scenario.Profile{Delay: 5}}}}
		x := startExecution(t.Context(), e, w, 150*time.Millisecond)
		select {
		case <-x.done:
		case <-time.After(2 * time.Second):
			t.Fatal("watchdog stalled")
		}
		var h Hello
		x.snapshot(&h)
		if e.cleaned != 1 || e.down && e.count != 2 || !e.down && e.count != 1 || !e.fail && h.State != "expired" || e.fail && h.State != "failed" {
			t.Fatalf("bad watchdog: %+v %+v", e, h)
		}
	}
}

func TestCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	id := hello().Session
	if err := persist(filepath.Join(dir, "run-"+id+".json"), Report{Run: Run{ID: id, Live: true}}); err != nil {
		t.Fatal(err)
	}
	c := openTest(t, dir)
	if h := c.Status().History; len(h) != 1 || h[0].State != "expired" {
		t.Fatal("resumed after unclean shutdown")
	}
	if err := os.WriteFile(filepath.Join(dir, "topology.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, true); err == nil {
		t.Fatal("silently accepted corrupted topology")
	}
}
