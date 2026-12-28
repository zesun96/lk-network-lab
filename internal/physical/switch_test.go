package physical

import (
	"testing"

	"lk-network-lab/internal/physnet"
)

func TestMoveRehearsal(t *testing.T) {
	c := openTest(t, t.TempDir())
	q := MoveRequest{Revision: c.Status().Topology.Revision, From: "a", To: "b", Duration: 5000}
	p, err := c.PreviewMove(q)
	if err != nil || p.Blocked == "" || p.Move.Port != "P1" || p.Move.OldVLAN != 110 || p.Move.NewVLAN != 120 {
		t.Fatal(p, err)
	}
	for _, alter := range []func(*MoveRequest){
		func(r *MoveRequest) { r.Revision++ }, func(r *MoveRequest) { r.Duration = 500 }, func(r *MoveRequest) { r.Duration = 300001 },
		func(r *MoveRequest) { r.To = "a" }, func(r *MoveRequest) { r.From = "unknown" },
	} {
		x := q
		alter(&x)
		if _, err := c.PreviewMove(x); err == nil {
			t.Fatal("accepted invalid preview", x)
		}
	}
	q.Fingerprint = p.Fingerprint
	q.Live, q.Confirm = true, true
	if _, err := c.StartMove(q); err == nil {
		t.Fatal("accepted offline switch command")
	}
	q.Live, q.Confirm = false, false
	run, err := c.StartMove(q)
	if err != nil || run.Move == nil || run.Live {
		t.Fatal(run, err)
	}
	if _, err := c.StartMove(q); err == nil {
		t.Fatal("concurrent move accepted")
	}
	if err := c.Stop(run.ID); err != nil {
		t.Fatal(err)
	}
	if s := c.Status(); s.Active != nil || s.History[0].State != "stopped" {
		t.Fatal(s)
	}
}

func TestMoveRequiresLocalPermission(t *testing.T) {
	c := openTest(t, t.TempDir())
	d := phoneDesign()
	d.Network.Connections[2].Scope = "all"
	d.Network.Connections[3].Scope = "all"
	top, err := c.SaveDesign(d)
	if err != nil {
		t.Fatal(err)
	}
	q := MoveRequest{Revision: top.Revision, From: "a", To: "b", Duration: 10000, Live: true}
	h := enrolled()
	syncAgent := func() Directive {
		t.Helper()
		result, err := c.Sync(h)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	syncAgent()
	view, err := c.Workspace(nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Management = &Management{Applied: &view.Policy}
	syncAgent()
	p, err := c.PreviewMove(q)
	if err != nil || p.Blocked == "" {
		t.Fatal("no local switch mapping", err)
	}
	access := physnet.Access{Device: "switch", Label: "P1", Home: "a", Allow: []string{"b"}}
	h.Management = &Management{Applied: &view.Policy, Access: []physnet.Access{access}}
	syncAgent()
	p, err = c.PreviewMove(q)
	if err != nil || p.Blocked != "" || len(p.Clients) != 1 {
		t.Fatal(p, err)
	}
	q.Fingerprint = p.Fingerprint
	if _, err := c.StartMove(q); err == nil {
		t.Fatal("missing confirmation")
	}
	q.Confirm = true
	q.Duration += 1000
	if _, err := c.StartMove(q); err == nil {
		t.Fatal("stale preview")
	}
	q.Duration -= 1000
	run, err := c.StartMove(q)
	if err != nil {
		t.Fatal(err)
	}
	cmd := syncAgent()
	if cmd.Start == nil || cmd.LeaseID != run.ID || cmd.Start.Move == nil {
		t.Fatal("missing command")
	}
	if err := allowedWork(*cmd.Start, h.Management, h.Ports); err != nil {
		t.Fatal(err)
	}
	if allowedWork(*cmd.Start, nil, h.Ports) == nil {
		t.Fatal("port move without management")
	}
	for _, alter := range []func(*Work){
		func(w *Work) { w.Move.NewVLAN = 150 }, func(w *Work) { w.Move.OldVLAN = 10 }, func(w *Work) { w.Move.Port = "P2" },
		func(w *Work) { w.Move.Device = "router" }, func(w *Work) { w.Target = "b" }, func(w *Work) { w.Client = "10.61.10.20" },
		func(w *Work) { w.Duration = 31000 }, func(w *Work) { w.Steps = []Step{{}} }, func(w *Work) { w.Policy = "" },
	} {
		work, m := *cmd.Start, *cmd.Start.Move
		work.Move = &m
		alter(&work)
		if allowedWork(work, h.Management, h.Ports) == nil {
			t.Fatal("accepted altered job", work)
		}
	}
	h.RunID = run.ID
	h.State, h.Applied, h.Confirmed = "running", 1, []int{35}
	if syncAgent().LeaseID != run.ID {
		t.Fatal("lease lost")
	}
	if err := c.Stop(run.ID); err != nil {
		t.Fatal(err)
	}
	if syncAgent().LeaseID != "" {
		t.Fatal("lease renewed after stop")
	}
	h.State = "stopped"
	if syncAgent().Ack != run.ID || c.Status().Active != nil {
		t.Fatal("completion not acknowledged")
	}
}
