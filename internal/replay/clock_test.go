package replay

import (
	"encoding/json"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
	"strings"
	"testing"
)

func measurement(at, clock, u int64) Point {
	p := Point{Row: result.Row{At: at, Kind: "clockSync", Origin: "client"}}
	p.Detail.Clock, p.Detail.Uncertainty = clock, u
	return p
}

func clockTrace(shift int64) Trace {
	return Trace{Format: "lk-trace-v1", Duration: 20000, Rows: []Point{
		measurement(12000-shift, shift, 4),
		sample(9000-shift, "sample", "client", 10),
		{Row: result.Row{At: 11000, Kind: "participant_resumed", Origin: "sfu"}},
		measurement(4000-shift, shift, 6),
		{Row: result.Row{At: 10200 - shift, Kind: "reconnecting", Origin: "client"}},
	}}
}

func TestFitClocksAcrossDevicesWithoutMovingSFU(t *testing.T) {
	g := Group{Format: "lk-traces-v1", Duration: 20000, Traces: []Trace{clockTrace(3000), clockTrace(-1000)}}
	before, _ := json.Marshal(g)
	raw, err := DeriveGroup(g, Options{Step: 1000}, 0)
	if err != nil || len(raw.Reference.Alignment) > 0 {
		t.Fatal(raw, err)
	}
	rawTimes := map[int]bool{}
	for _, e := range raw.Timeline {
		if e.Down != nil && e.Down.Loss > 0 {
			rawTimes[e.At-raw.Reference.Lead] = true
		}
	}
	if !rawTimes[5000] || !rawTimes[9000] {
		t.Fatal(raw.Timeline)
	}
	p, err := DeriveGroup(g, Options{Step: 1000, AlignClocks: true}, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ref := p.Reference
	if len(ref.Alignment) != 2 || ref.Alignment[0].Shift != 3000 || ref.Alignment[1].Shift != -1000 || ref.Alignment[1].Samples != 2 || ref.Alignment[1].Uncertainty != 9 {
		t.Fatalf("%+v", ref.Alignment)
	}
	// A server resume is a timestamp, not a client-reported recovery duration.
	if ref.Recovery != 0 || len(ref.Marks) != 2 || ref.Marks[0].At != ref.Lead+10200 ||
		ref.Marks[1].At != ref.Lead+11000 || ref.Marks[1].Event != "participant_resumed" {
		t.Fatalf("SFU timing changed: %+v", ref)
	}
	matched := map[string]bool{}
	for _, e := range p.Timeline {
		if e.Down != nil && e.Down.Loss > 0 {
			if e.At != ref.Lead+8000 {
				t.Fatalf("%+v", e)
			}
			matched[e.Link] = true
		}
	}
	if !matched["u1-wifi"] || !matched["u2-wifi"] {
		t.Fatal(matched)
	}
	after, _ := json.Marshal(g)
	if string(before) != string(after) {
		t.Fatal("alignment modified the original capture")
	}
	var round scenario.Plan
	b, _ := json.Marshal(p)
	if err = json.Unmarshal(b, &round); err != nil || round.Validate() != nil {
		t.Fatal(err)
	}
	round.Reference.Alignment = round.Reference.Alignment[:1]
	if round.Validate() == nil {
		t.Fatal("partial alignment was accepted")
	}
	round.Reference.GroupSize = 0
	round.Reference.Alignment[0].Shift = 10001
	if round.Validate() == nil {
		t.Fatal("out-of-range adjustment was accepted")
	}
}

func TestClockQualityAndCoverage(t *testing.T) {
	for _, check := range []struct {
		name, want string
		change     func(*Trace)
	}{
		{"stale duplicate", "two independent", func(x *Trace) { x.Rows[3] = x.Rows[0] }},
		{"no independent ACK", "two independent", func(x *Trace) {
			for i := range x.Rows {
				if x.Rows[i].Kind == "clockSync" {
					x.Rows[i].Kind = "networkTrace"
				}
			}
		}},
		{"uncertain", "two independent", func(x *Trace) { x.Rows[3].Detail.Uncertainty = 126 }},
		{"jump", "disagree", func(x *Trace) { x.Rows[3].Detail.Clock += 600 }},
		{"excessive", "exceeds", func(x *Trace) { x.Rows[0].Detail.Clock = 1 << 62 }},
		{"invalid", "invalid", func(x *Trace) { x.Rows[3].Detail.Uncertainty = 0 }},
		{"untrusted", "known event sources", func(x *Trace) { x.Rows[3].Origin = "sfu" }},
		{"incomplete", "outside", func(x *Trace) { x.Rows = append(x.Rows, sample(19800, "sample", "client", 0)) }},
		{"gap", "do not cover", func(x *Trace) { x.Duration = 110000; x.Rows[0].At = 85000 }},
		{"uncovered tail", "do not cover", func(x *Trace) { x.Duration = 110000; x.Rows = append(x.Rows, sample(85000, "sample", "client", 0)) }},
	} {
		t.Run(check.name, func(t *testing.T) {
			x := clockTrace(500)
			check.change(&x)
			if _, err := Derive(x, Options{AlignClocks: true}); err == nil || !strings.Contains(err.Error(), check.want) {
				t.Fatal(err)
			}
		})
	}
	g := Group{Format: "lk-traces-v1", Duration: 20000, Traces: []Trace{clockTrace(500), clockTrace(0)}}
	g.Traces[1].Rows = g.Traces[1].Rows[1:]
	if _, err := DeriveGroup(g, Options{AlignClocks: true}, 0); err == nil || !strings.Contains(err.Error(), "participant 2:") {
		t.Fatal(err)
	}
}
