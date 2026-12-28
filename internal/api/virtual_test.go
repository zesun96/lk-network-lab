package api

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"lk-network-lab/internal/physical"
	"lk-network-lab/internal/virtual"
)

func TestPVEIsOptInAndSeparate(t *testing.T) {
	j, h := fixture(t)
	if !strings.Contains(call(t, h, "GET", "/api/catalog", nil, 200), `"pve":false`) {
		t.Fatal("PVE appeared without enrollment")
	}
	call(t, h, "GET", "/pve/physical.html", nil, 404)
	dir := filepath.Join(t.TempDir(), "identity")
	if err := physical.PairPVE(dir, "192.168.1.2:19447", "192.168.1.3", 19448); err != nil {
		t.Fatal(err)
	}
	p, err := physical.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	v, err := physical.OpenPVE(t.TempDir(), filepath.Join(dir, "controller"), func(string, int, string) (*virtual.SFU, error) { t.Error("unexpected SFU launch"); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	h = j.WithPhysical(p).WithVirtual(v).Handler(local, trusted)
	call(t, h, "GET", "/pve/", nil, 302)
	for _, path := range []string{"physical.html", "devices.html", "physical.js", "ui/language.js", "ui/lab.js", "api/catalog", "api/scenarios", "api/physical/network"} {
		call(t, h, "GET", "/pve/"+path, nil, 200)
	}
	if !strings.Contains(call(t, h, "GET", "/api/catalog", nil, 200), `"pve":true`) {
		t.Fatal("PVE link missing")
	}
	for _, prefix := range []string{"", "/pve"} {
		data := call(t, h, "GET", prefix+"/api/physical/status", nil, 200)
		var s physical.Status
		if err = json.Unmarshal([]byte(data), &s); err != nil {
			t.Fatal(err)
		}
		if (s.Virtual != nil) != (prefix == "/pve") || (s.Topology.Network != nil) != (prefix == "/pve") {
			t.Fatal("wrong inventory")
		}
	}
	edit := physical.DeviceEdit{Revision: 1, Device: physical.Device{ID: "virtual-only", Name: "Virtual", Kind: "client"}}
	call(t, h, "POST", "/pve/api/physical/devices", edit, 200)
	call(t, h, "GET", "/pve/api/physical/devices/virtual-only", nil, 200)
	call(t, h, "GET", "/api/physical/devices/virtual-only", nil, 404)
	if p.Status().Topology.Revision != 1 {
		t.Fatal("changed physical inventory")
	}
	call(t, h, "POST", "/pve/api/physical/call", map[string]bool{"start": true}, 409)
	call(t, h, "POST", "/pve/api/physical/call", map[string]any{"start": true, "server": "elsewhere"}, 400)
	call(t, h, "POST", "/pve/api/physical/call", map[string]any{}, 400)
	call(t, h, "POST", "/api/physical/call", map[string]bool{"start": true}, 405)
	call(t, h, "POST", "/pve/api/run", nil, 405)
	r := httptest.NewRequest("POST", "http://"+trusted+"/pve/api/physical/call", strings.NewReader(`{"start":true}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("PVE bypassed the lab origin guard")
	}
}
