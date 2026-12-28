package api

import (
	"encoding/json"
	"strings"
	"testing"

	"lk-network-lab/internal/physical"
)

func TestDeviceRoutes(t *testing.T) {
	c, err := physical.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	j, _ := fixture(t)
	h := j.WithPhysical(c).Handler(local, trusted)
	const path = "/api/physical/"
	get := func(key string, code int) string { return call(t, h, "GET", path+key, nil, code) }
	post := func(key string, q any, code int) string { return call(t, h, "POST", path+key, q, code) }
	var w physical.Workspace
	if err := json.Unmarshal([]byte(get("network", 200)), &w); err != nil || w.Revision != 1 || w.Managed {
		t.Fatal(err)
	}
	dev := physical.Device{ID: "phone", Kind: "client", Name: "Private phone", IP: "10.61.10.55"}
	req := physical.DeviceEdit{Revision: 1, Device: dev}
	post("devices", req, 200)
	post("devices", req, 409)
	if !strings.Contains(get("devices?q=Priv&kind=client", 200), "phone") || strings.Contains(get("devices?kind=switch", 200), "phone") {
		t.Fatal("bad query")
	}
	req.Revision = 2
	req.Device.Name = "Edited"
	post("devices/phone", req, 200)
	if !strings.Contains(get("devices/phone", 200), "Edited") {
		t.Fatal("did not update device")
	}
	w.Design.Revision = 3
	w.Network.Devices = append(w.Network.Devices, req.Device)
	w.Network.Connections = append(w.Network.Connections, physical.Cable{From: "phone", To: "ap-1"})
	post("network/check", w.Design, 200)
	if c.Status().Topology.Revision != 3 {
		t.Fatal("preview changed revision")
	}
	post("network", w.Design, 200)
	post("devices/phone/delete", physical.DeviceEdit{Revision: 4}, 409)
	post("devices/phone/delete", physical.DeviceEdit{Revision: 4, Detach: true}, 200)
	get("devices/phone", 404)
	get("network/versions/4", 200)
	get("network/versions/900", 404)
	post("network/restore", map[string]int{"version": 4, "revision": 5}, 200)
	if !strings.Contains(get("devices/phone", 200), "ap-1") {
		t.Fatal("did not restore wiring")
	}
	post("network/publish", physical.Publish{Revision: 6, Confirm: true, Fingerprint: "offline"}, 409)
	for _, route := range []string{"devices", "devices/phone", "network", "network/publish", "network/check", "network/restore"} {
		post(route, map[string]string{"interface": "wan", "command": "unknown"}, 400)
	}
}
