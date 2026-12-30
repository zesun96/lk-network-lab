package api

import (
	"encoding/json"
	"testing"

	"lk-network-lab/internal/library"
	"lk-network-lab/internal/scenario"
)

func TestInterconnectExport(t *testing.T) {
	_, h := fixture(t)
	const url = "/api/mesh-trace"
	p := scenario.Presets()[0]
	body := map[string]any{"scenario": p, "primary": "wifi", "backup": "studio"}
	var trace scenario.InterconnectTrace
	raw := call(t, h, "POST", url, body, 200)
	if err := json.Unmarshal([]byte(raw), &trace); err != nil || len(trace.Timeline) != 3 || trace.Timeline[1].Down.Rate != 400 {
		t.Fatal(raw, err)
	}
	body["primary"] = "studio"
	call(t, h, "POST", url, body, 400)
	body["primary"] = "absent"
	call(t, h, "POST", url, body, 400)
	body["primary"] = "wifi"
	body["command"] = "ignored"
	call(t, h, "POST", url, body, 400)
}

func TestScenarioRoutes(t *testing.T) {
	_, h := fixture(t)
	const path = "/api/scenarios"
	getRecord := func(s string) library.Record {
		t.Helper()
		var r library.Record
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	catalog := call(t, h, "GET", "/api/catalog", nil, 200)
	var data struct {
		Blank scenario.Plan `json:"blank"`
	}
	if err := json.Unmarshal([]byte(catalog), &data); err != nil || data.Blank.Validate() != nil || len(data.Blank.Timeline) != 0 {
		t.Fatal("expected a valid clean starter", err)
	}
	invalid := data.Blank
	invalid.Duration = -1
	call(t, h, "POST", path, map[string]any{"scenario": invalid}, 400)
	call(t, h, "POST", path, map[string]any{"scenario": data.Blank, "id": "preset"}, 400)
	first := getRecord(call(t, h, "POST", path, map[string]any{"scenario": data.Blank}, 201))
	url := path + "/" + first.ID
	if getRecord(call(t, h, "GET", url, nil, 200)).Revision != first.Revision {
		t.Fatal("wrong saved scenario")
	}
	call(t, h, "POST", path, map[string]any{"scenario": data.Blank}, 409)
	next := first.Plan
	next.Name = "test scenario"
	updated := getRecord(call(t, h, "POST", url, map[string]any{"scenario": next, "revision": first.Revision}, 200))
	call(t, h, "POST", url, map[string]any{"scenario": next, "revision": first.Revision}, 409)
	call(t, h, "POST", url+"/delete", map[string]string{"revision": first.Revision}, 409)
	call(t, h, "POST", url+"/delete", nil, 409)
	call(t, h, "POST", path+"/0/delete", map[string]string{"revision": updated.Revision}, 404)
	call(t, h, "POST", url+"/delete", map[string]string{"revision": updated.Revision}, 200)
	call(t, h, "GET", url, nil, 404)
	if call(t, h, "GET", path, nil, 200) != "[]\n" || catalog != call(t, h, "GET", "/api/catalog", nil, 200) {
		t.Fatal("unexpected library or preset mutation")
	}
}
