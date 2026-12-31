package scenario

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestInterconnectProjection(t *testing.T) {
	p := Presets()[0]
	fp := p.Fingerprint()
	trace, err := p.Interconnect("wifi", "")
	if err != nil || len(trace.Timeline) != 3 || trace.Duration != 24000 || trace.Version != 1 || trace.Seed != p.Seed || fp != p.Fingerprint() {
		t.Fatal(err, trace)
	}
	first := trace.Timeline[0]
	last := trace.Timeline[2]
	if first.Path != 1 || first.At != 4000 || first.Up != nil || *first.Down != (Profile{Delay: 65, Jitter: 12, Loss: 3, Burst: 2}) ||
		last.At != 17000 || last.Down == nil || *last.Down != (Profile{}) || trace.Paths[1] != (InterconnectPath{}) {
		t.Fatal("lost disabled directions or reset")
	}
	for _, pair := range [][2]string{{"wifi", "wifi"}, {"bad", "wifi"}, {"wifi", "missing"}, {"", "wifi"}} {
		if _, err = p.Interconnect(pair[0], pair[1]); !errors.Is(err, ErrMeshLinks) {
			t.Fatal(pair, err)
		}
	}
}
func TestInterconnectMinimization(t *testing.T) {
	p := Base("private capture", 10000)
	p.Links[0].Up = Profile{Delay: 11}
	p.Links[1].Down = Profile{Loss: 1}
	p.Links[1].Signal = true
	p.Timeline = []Change{{At: 10, Link: "studio", Signal: Bool(true)}, {At: 50, Peer: "sender", Rebind: true},
		{At: 100, Link: "wifi", Signal: Bool(false), Down: &Profile{Block: true}},
		{At: 100, Link: "studio", Up: &Profile{Rate: 345}}}
	trace, err := p.Interconnect("wifi", "studio")
	if err != nil || trace.Paths[0].Down.Loss != 1 || trace.Paths[1].Up.Delay != 11 ||
		len(trace.Timeline) != 2 || !trace.Timeline[0].Down.Block || trace.Timeline[1].Path != 2 || trace.Timeline[1].Up.Rate != 345 {
		t.Fatal(trace, err)
	}
	data, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"studio", "sender", "viewer", "wifi", "private", "signal", "rebind", "name", "reference"} {
		if strings.Contains(string(data), name) {
			t.Fatalf("unexpected field %s", name)
		}
	}
	slot, err := ReadOpportunities(strings.NewReader("0\n10\n20\n"), 20)
	if err != nil {
		t.Fatal(err)
	}
	p.Links[0].Up.Opportunities = slot
	if _, err = p.Interconnect("wifi", "studio"); !errors.Is(err, ErrMeshOpportunities) {
		t.Fatal(err)
	}
	if _, err = p.Interconnect("wifi", ""); err != nil {
		t.Fatal(err)
	}
	p.Timeline[2].Down = &Profile{Opportunities: slot}
	if _, err = p.Interconnect("wifi", ""); !errors.Is(err, ErrMeshOpportunities) {
		t.Fatal(err)
	}
	p.Duration = 0
	if _, err = p.Interconnect("wifi", ""); err == nil {
		t.Fatal("invalid plan")
	}
}
func TestReserveInterconnect(t *testing.T) {
	raw, err := os.ReadFile("../../examples/mesh-reserve.json")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := plan.Interconnect("wifi", "backup")
	if err != nil || trace.Seed != 93 || trace.Duration != 42000 || len(trace.Timeline) != 6 {
		t.Fatal(trace, err)
	}
	// The backup here is the second interconnect on plane A. Plane B
	// remains outside the trace and serves both viewers throughout.
	steps := trace.Timeline
	for i, at := range []int{3000, 8000, 12000, 24000, 29000, 32000} {
		change := steps[i]
		if int(change.At) != at || int(change.Path) != []int{1, 1, 2, 1, 2, 1}[i] ||
			change.Up == nil || change.Down == nil ||
			change.Up.Block != (i == 1 || i == 2) || change.Up.Block != change.Down.Block {
			t.Fatal(i, change)
		}
	}
	if steps[0].Up.Rate != 64 || steps[0].Down.Rate != 48 ||
		steps[3].Up.Delay != 20 || steps[3].Down.Delay != 20 {
		t.Fatal("missing throttling or gradual recovery")
	}
	for _, step := range steps[4:] {
		if *step.Up != (Profile{}) || *step.Down != (Profile{}) {
			t.Fatal("link left impaired")
		}
	}
}

func TestInterconnectExample(t *testing.T) {
	raw, err := os.ReadFile("../../examples/mesh-interconnect.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := p.Interconnect("wifi", "backup")
	if err != nil || trace.Duration != 80000 || len(trace.Timeline) != 9 {
		t.Fatal(trace, err)
	}
	for i, e := range Presets()[0].Timeline {
		s := trace.Timeline[i]
		if s.At != e.At || *s.Down != *e.Down {
			t.Fatal("example no longer matches burst preset")
		}
	}
}
