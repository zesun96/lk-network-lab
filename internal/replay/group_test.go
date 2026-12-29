package replay

import (
	"strings"
	"testing"

	"lk-network-lab/internal/result"
)

func TestAlignedGroup(t *testing.T) {
	g := Group{Format: "lk-traces-v1", Duration: 6000}
	for i := range 3 {
		start := int64((1 + i) * 1000)
		a := sample(start, "sample", "client", int64(1+i))
		a.Peer = "private-name"
		g.Traces = append(g.Traces, Trace{Format: "lk-trace-v1", Duration: g.Duration, Rows: []Point{
			a, {Row: result.Row{Kind: "network", Reason: "wifi", At: 0}}, {Row: result.Row{Kind: "network", Reason: "cellular", At: 4000}},
		}})
	}
	p, err := DeriveGroup(g, Options{Step: 1000, Handoffs: true}, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Peers) != 3 || p.Reference.GroupSize != 3 || len(p.Links) != 10 {
		t.Fatal(p)
	}
	applied, rebinds := 0, 0
	for i, e := range p.Timeline {
		if i != 0 && e.At < p.Timeline[i-1].At {
			t.Fatal("unsorted")
		}
		if e.Down != nil && e.Down.Loss > 0 {
			if e.At != p.Reference.Lead+1000*applied {
				t.Fatalf("%+v offset %d", e, p.Reference.Lead)
			}
			applied++
		}
		if e.Rebind {
			if len(e.Path) != 3 || !strings.HasPrefix(e.Path[0], e.Peer+"-") || e.Path[2] != "shared" {
				t.Fatal(e)
			}
			rebinds++
		}
	}
	if rebinds != 3 || applied != 3 {
		t.Fatal(p.Timeline)
	}
	q, err := DeriveGroup(g, Options{}, 0)
	if err != nil || len(q.Peers[0].Path) != 1 || q.Peers[0].Path[0] == q.Peers[1].Path[0] {
		t.Fatal(q, err)
	}
	g.Traces[0].Duration++
	if _, err = DeriveGroup(g, Options{}, 0); err == nil {
		t.Fatal("mismatched window accepted")
	}
	g.Traces[0].Duration--
	g.Traces[1].Partial = true
	if _, err = DeriveGroup(g, Options{}, 0); err == nil {
		t.Fatal("partial trace accepted")
	}
}
