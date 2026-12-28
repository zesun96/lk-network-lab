package api

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lk-network-lab/internal/physical"
	"lk-network-lab/internal/physnet"
)

// The UI uses the real API, version store and deployment log. Only the
// enrolled gateway is simulated. No listener for real gateway traffic exists.
func TestManagedBrowser(t *testing.T) {
	if os.Getenv("LAB_DEVICE_BROWSER") != "1" {
		t.Skip("set LAB_DEVICE_BROWSER=1 for the Playwright test")
	}
	c, err := physical.Open(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	d := physical.DesignFrom(c.Status().Topology)
	d.Network.Devices = append(d.Network.Devices, physical.Device{ID: "phone", Name: "QA phone", Kind: "client", IP: "10.61.10.20"})
	d.Network.Connections = append(d.Network.Connections, physical.Cable{From: "phone", To: "ap-1"})
	d.Network.Connections[2].Scope = "clients"
	if _, err := c.SaveDesign(d); err != nil {
		t.Fatal(err)
	}
	h := physical.Hello{Session: "c123c123c123c123c123c123", Enabled: true,
		Management: &physical.Management{Access: []physnet.Access{{Device: "switch", Label: "P1", Home: "a", Allow: []string{"b"}}}},
		Ports:      []physical.Port{{ID: "a", VLAN: 110, Subnet: "10.61.10.0/24", Up: true}, {ID: "b", VLAN: 120, Subnet: "10.61.20.0/24", Up: true}}}
	if _, err := c.Sync(h); err != nil {
		t.Fatal(err)
	}
	j, _ := fixture(t)
	server := httptest.NewUnstartedServer(nil)
	host := server.Listener.Addr().String()
	if !strings.HasPrefix(host, "127.0.0.1:") {
		t.Skip("requires IPv4 loopback")
	}
	server.Config.Handler = j.WithPhysical(c).Handler(host, "")
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		attempts := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				cmd, err := c.Sync(h)
				if err != nil || cmd.Start != nil {
					t.Error("unexpected gateway request", err)
					return
				}
				if cmd.Configure != nil {
					attempts++
					// Replace the entire snapshot. Previous reports may still be in use.
					m := *h.Management
					m.Receipt = &physical.Receipt{ID: cmd.Configure.ID}
					if attempts == 2 {
						m.Receipt.Error = "gateway port preflight failed"
					} else {
						m.Applied = &cmd.Configure.Policy
					}
					h.Management = &m
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	script := filepath.Join("..", "..", "tests", "managed.cjs")
	cmd := exec.CommandContext(ctx, "node", script, server.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	w, err := c.Workspace(nil)
	if err != nil || !w.Current || len(w.Deployments) != 3 || w.Deployments[1].State != "failed" || w.Active != nil || len(c.Status().History) != 0 {
		t.Fatal("unexpected deployment state", w.Deployments, err)
	}
}
