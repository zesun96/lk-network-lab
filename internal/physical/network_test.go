package physical

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lk-network-lab/internal/physnet"
)

func phoneDesign() Design {
	d := DesignFrom(DefaultTopology())
	d.Network.Devices = append(d.Network.Devices, Device{ID: "phone", Kind: "client", Name: "Test phone", IP: "10.61.10.20"})
	d.Network.Connections = append(d.Network.Connections, Cable{From: "phone", To: "ap-1"})
	d.Network.Connections[2].Scope = "clients"
	d.Network.Connections[2].MaxSeconds = 30
	d.Network.Connections[3].Scope = "monitor"
	return d
}
func enrolled() Hello {
	h := hello()
	h.Ports[0].VLAN = 110
	h.Ports = append(h.Ports, Port{ID: "b", Up: true, Subnet: "10.61.20.0/24", VLAN: 120})
	h.Management = &Management{}
	return h
}

func TestGraph(t *testing.T) {
	l, err := Analyze(phoneDesign())
	if err != nil || len(l.Paths) != 2 || len(l.Unmapped) != 0 || l.Paths[0].Clients[0].ID != "phone" || !slices.Equal(l.Paths[0].Trail, []string{"ap-1", "switch", "gateway", "sfu"}) {
		t.Fatalf("%v %+v", err, l)
	}
	if _, err := Analyze(Design{Mode: "vlan", Network: Network{Devices: []Device{}, Connections: []Cable{}}}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Network){
		func(n *Network) { n.Devices[2].ID = "gateway" },
		func(n *Network) { n.Devices[2].IP = "10.61.10.20" },
		func(n *Network) { n.Devices[1].Name = "\n" },
		func(n *Network) { n.Devices[1].IP = "https://example.org" },
		func(n *Network) { n.Devices[1].Notes = strings.Repeat("e", 513) },
		func(n *Network) { n.Devices[1].Position = &Position{X: -1} },
		func(n *Network) { n.Connections[0].To = "gone" },
		func(n *Network) { n.Connections[1].To = "switch" },
		func(n *Network) { n.Connections[1].Outlet = " p1 " },
		func(n *Network) { n.Connections[2].Port = "P2" },
		func(n *Network) { n.Connections[2].VLAN = 4095 },
		func(n *Network) { n.Connections[3].Link = "a" },
		func(n *Network) { n.Connections[4].Link = "lan" },
		func(n *Network) { n.Connections[2].MaxSeconds = 301 },
		func(n *Network) { n.Connections[4].Scope = "clients" },
		func(n *Network) { n.Connections = append(n.Connections, n.Connections[3]) },
		func(n *Network) {
			n.Connections[1] = Cable{From: "switch", To: "gateway", Link: "double", Scope: "all", MaxSeconds: 5}
		},
		func(n *Network) {
			n.Devices = append(n.Devices, Device{ID: "s2", Kind: "switch", Name: "extra"})
			n.Connections[1].To = "s2"
			n.Connections = append(n.Connections, Cable{From: "s2", To: "switch"})
		},
	} {
		d := phoneDesign()
		change(&d.Network)
		if _, err := Analyze(d); err == nil {
			t.Errorf("accepted invalid graph: %+v", d)
		}
	}
}

func TestVersionsAndLegacy(t *testing.T) {
	dir := t.TempDir()
	initial := DefaultTopology()
	initial.Gateway = "Existing gateway"
	initial.Revision = 9
	if err := persist(filepath.Join(dir, "topology.json"), initial); err != nil {
		t.Fatal(err)
	}
	c := openTest(t, dir)
	w, err := c.Workspace(nil)
	if err != nil || w.Revision != 9 || !w.FromLegacy || w.Network.Devices[0].Name != initial.Gateway {
		t.Fatal(err)
	}
	if top, err := c.SaveDesign(w.Design); err != nil || top.Revision != 10 || !slices.Equal(top.Links, initial.Links) {
		t.Fatal("failed to convert saved labels", err)
	}
	if _, err := c.Update(initial); err == nil {
		t.Fatal("legacy edit overwrote the inventory")
	}
	if _, err := c.SaveDesign(w.Design); err == nil {
		t.Fatal("stale edit")
	}
	top, err := c.ChangeDevice("ap-1", "delete", DeviceEdit{Revision: 10, Detach: true})
	if err != nil || len(top.Links) != 1 {
		t.Fatal(err)
	}
	if _, err = c.Restore(11, 9); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c = openTest(t, dir)
	w, err = c.Workspace(nil)
	if err != nil || w.Revision != 12 || w.FromLegacy || len(w.Versions) != 3 || len(w.Paths) != 2 {
		t.Fatal("version rollback lost cables", err)
	}
	for i := 0; i < VersionLimit+2; i++ {
		if _, err := c.SaveDesign(DesignFrom(c.Status().Topology)); err != nil {
			t.Fatal(err)
		}
	}
	w, err = c.Workspace(nil)
	if err != nil || len(w.Versions) != VersionLimit {
		t.Fatal("history unbounded")
	}
	if _, err = c.Version(9); err == nil {
		t.Fatal("expired version")
	}
}

func TestManagedPolicy(t *testing.T) {
	base := t.TempDir()
	c := openTest(t, base)
	top, err := c.SaveDesign(phoneDesign())
	if err != nil {
		t.Fatal(err)
	}
	h := enrolled()
	sync := func() Directive {
		t.Helper()
		// Simulate the wire boundary, including ownership of slice data.
		input, _ := json.Marshal(h)
		var isolated Hello
		if err := json.Unmarshal(input, &isolated); err != nil {
			t.Fatal(err)
		}
		d, err := c.Sync(isolated)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	sync()
	w, err := c.Workspace(nil)
	if err != nil || w.Fingerprint == "" || w.Current {
		t.Fatal("no deployment preview", err, w.Problems)
	}
	if _, err := c.Start(requestFor(t, top, true)); err == nil {
		t.Fatal("unmanaged work")
	}
	req := Publish{Revision: w.Revision, Fingerprint: w.Fingerprint}
	if _, err := c.Publish(req); err == nil {
		t.Fatal("unconfirmed deployment")
	}
	req.Confirm = true
	dep, err := c.Publish(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Publish(req); err == nil {
		t.Fatal("concurrent deployment")
	}
	if _, err = c.SaveDesign(w.Design); err == nil {
		t.Fatal("concurrent edit")
	}
	cmd := sync().Configure
	if cmd == nil || sync().Configure.ID != dep.ID {
		t.Fatal("not retried")
	}
	g := &Gateway{cfg: GatewayConfig{Enabled: true, Managed: true, Network: physnet.Config{StateDir: t.TempDir()}}, engine: &probeEngine{}}
	g.install(t.Context(), h.Management, *cmd, h.Ports)
	if h.Management.Receipt.Error != "" {
		t.Fatal(h.Management.Receipt.Error)
	}
	g.install(t.Context(), h.Management, *cmd, h.Ports)
	if sync().Configure != nil {
		t.Fatal("resent applied command")
	}
	w, _ = c.Workspace(nil)
	if !w.Current || w.Deployments[0].State != "applied" || !c.Status().PolicyReady || w.Fingerprint != "" {
		t.Fatal("invalid receipt")
	}
	m, err := g.management()
	if err != nil || m.fingerprint() != dep.Digest {
		t.Fatal("gateway policy lost after restart")
	}
	for _, ip := range []string{"", "10.61.10.21", "10.61.20.20"} {
		if allowedWork(Work{Target: "a", Policy: dep.Digest, Client: ip, Duration: 5000}, m, h.Ports) == nil {
			t.Fatalf("escaped registered hosts: %s", ip)
		}
	}
	for _, work := range []Work{
		{Target: "a", Duration: 3001, Client: "10.61.10.20"},
		{Target: "a", Duration: 31000, Client: "10.61.10.20", Policy: dep.Digest},
		{Target: "b", Policy: dep.Digest, Duration: 3000},
	} {
		if allowedWork(work, m, h.Ports) == nil {
			t.Fatal("unsafe job")
		}
	}
	q := requestFor(t, top, true)
	if _, err = c.Start(q); err == nil {
		t.Fatal("scope bypass")
	}
	q.Client = "10.61.10.20"
	preview, _ := Compile(top, q)
	q.Fingerprint = preview.Fingerprint
	if _, err = c.Start(q); err != nil {
		t.Fatal(err)
	}
	work := sync().Start
	if work == nil || allowedWork(*work, m, h.Ports) != nil {
		t.Fatal("valid job rejected")
	}
	c.Close()
	c = openTest(t, base)
	sync()
	w, _ = c.Workspace(nil)
	if !w.Current || w.Deployments[0].ID != dep.ID {
		t.Fatal("missing configuration after restart")
	}
	h.Ports[0].VLAN = 120
	sync()
	w, _ = c.Workspace(nil)
	if w.Current || w.Fingerprint != "" || len(w.Problems) == 0 {
		t.Fatal("VLAN drift not detected")
	}
}

func TestDeploymentFailure(t *testing.T) {
	for _, reason := range []string{"agent", "timeout", "restart", "mismatch", "session"} {
		t.Run(reason, func(t *testing.T) {
			dir := t.TempDir()
			c := openTest(t, dir)
			h := enrolled()
			if _, err := c.SaveDesign(phoneDesign()); err != nil {
				t.Fatal(err)
			}
			c.Sync(h)
			w, _ := c.Workspace(nil)
			d, err := c.Publish(Publish{Revision: w.Revision, Fingerprint: w.Fingerprint, Confirm: true})
			if err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "timeout":
				c.mu.Lock()
				c.dispatch.until = time.Now().Add(-time.Second)
				c.mu.Unlock()
			case "restart":
				c.Close()
				c = openTest(t, dir)
			case "session":
				h.Enabled = false
			default:
				r := Receipt{ID: d.ID}
				if reason == "agent" {
					r.Error = "preflight failed"
				}
				h.Management = &Management{Receipt: &r}
			}
			res, err := c.Sync(h)
			w, _ = c.Workspace(nil)
			if err != nil || res.Configure != nil || w.Pending != nil || len(w.Deployments) != 1 || w.Deployments[0].State == "applied" {
				t.Fatalf("failed to close job: %+v", w.Deployments)
			}
		})
	}
}

func TestLargeSavedNetwork(t *testing.T) {
	dir := t.TempDir()
	c := openTest(t, dir)
	d := phoneDesign()
	for i := len(d.Network.Devices); i < DeviceLimit; i++ {
		id := fmt.Sprintf("phone-%d", i)
		d.Network.Devices = append(d.Network.Devices, Device{ID: id, Name: strings.Repeat("测试", 32), Kind: "client", Notes: strings.Repeat("测", 256)})
		d.Network.Connections = append(d.Network.Connections, Cable{From: id, To: "ap-1"})
	}
	for i := 0; i < 4; i++ {
		if _, err := c.SaveDesign(d); err != nil {
			t.Fatal(err)
		}
		d.Revision++
	}
	c.Close()
	stat, err := os.Stat(filepath.Join(dir, "topology.json"))
	if err != nil || stat.Size() < 1<<20 {
		t.Fatal("expected multi-MiB file", err)
	}
	again := openTest(t, dir)
	if len(again.Status().Topology.Network.Devices) != DeviceLimit {
		t.Fatal("operator inventory was truncated")
	}
}
