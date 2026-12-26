package scenario

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, p := range Presets() {
		buf, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		other, err := Decode(buf)
		if err != nil || p.Fingerprint() != other.Fingerprint() {
			t.Fatalf("preset %s: %v", p.Name, err)
		}
		other.Name = "Renamed"
		other.Reference = &Reference{Duration: 1000}
		if other.Fingerprint() != p.Fingerprint() {
			t.Fatal("metadata changed fingerprint")
		}
		other.Seed++
		if other.Fingerprint() == p.Fingerprint() {
			t.Fatal("seed must participate in comparisons")
		}
		if _, err = Decode(append(buf, buf...)); err == nil {
			t.Fatal("multiple payloads")
		}
		if _, err = Decode(bytes.Replace(buf, []byte(`"name"`), []byte(`"url":"ws://example.invalid","name"`), 1)); err == nil {
			t.Fatal("accepted a custom destination")
		}
	}
}
func TestInvalid(t *testing.T) {
	for i, change := range []func(*Plan){
		func(p *Plan) { p.Duration = 1 }, func(p *Plan) { p.Seed = -1 },
		func(p *Plan) { p.Peers[1].ID = "constructor" },
		func(p *Plan) { p.Peers[1].ID = "sender" },
		func(p *Plan) { p.Peers[1].Role = "publisher" },
		func(p *Plan) { p.Peers[0].Role = "duplex" },
		func(p *Plan) { p.Links[0].ID = "viewer" },
		func(p *Plan) { p.Peers[1].Path = []string{"wifi", "wifi"} },
		func(p *Plan) { p.Peers[1].Path = []string{"missing"} },
		func(p *Plan) { p.Links[1].Up.Loss = 101 },
		func(p *Plan) { p.Timeline[1].At = 1 },
		func(p *Plan) { p.Timeline[0].Peer = "viewer" },
		func(p *Plan) { p.Timeline[0].Down = nil },
		func(p *Plan) { p.Timeline[1] = Change{At: 5000, Peer: "viewer", Action: "shell"} },
		func(p *Plan) { p.Reference = &Reference{Duration: 24000, Lead: 1} },
		func(p *Plan) { p.Reference = &Reference{Duration: 5000, Marks: []Mark{{Event: "private"}}} },
	} {
		p := Presets()[0]
		change(&p)
		if p.Validate() == nil {
			t.Errorf("invalid plan %d was accepted", i)
		}
	}
}
