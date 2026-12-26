package replay

import (
	"encoding/json"
	"strings"
	"testing"

	"lk-network-lab/internal/result"
)

func sample(t int64, kind, origin string, lost int64) Point {
	return Point{Row: result.Row{At: t, Kind: kind, Origin: origin, Dir: "down", Duration: 1000, Packets: 90, Lost: lost, RTT: 100, Jitter: 10}}
}

func TestSelectBestSignalAndMarkUnknown(t *testing.T) {
	best := sample(1000, "networkTrace", "client", 10)
	best.Detail.Available = 456
	best.Detail.Freeze = 710
	trace := Trace{Format: "lk-trace-v1", Duration: 3500, Rows: []Point{sample(1000, "sample", "client", 150), best, sample(1000, "sample", "sfu", 150), sample(3000, "sample", "sfu", 0)}}
	p, err := Derive(trace, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ref := p.Reference
	if ref.HighRate != 1 || ref.Points != 4 || ref.PeakLoss != 10 || ref.MissingMs != 1500 || ref.MaxFreeze != 710 || ref.PeakJitter != 10 || ref.PeakRTT != 100 {
		t.Fatal(ref)
	}
	if len(p.Timeline) != 4 {
		t.Fatal(p.Timeline)
	}
	a := p.Timeline[0]
	if a.At != 2500 || a.Down.Loss != 10 || a.Down.Rate != 0 || a.Up.Loss != 0 || a.Up.Delay != 50 || a.Down.Delay != 50 {
		t.Fatal(a)
	}
	gap := p.Timeline[1]
	if gap.Down.Block || gap.Signal != nil && *gap.Signal || gap.Down.Loss != 0 {
		t.Fatal("capture gap was treated as an outage")
	}
	alt, err := Derive(trace, Options{EstimateRate: true})
	if err != nil || alt.Timeline[0].Down.Rate != 456 || !alt.Reference.EstimatedRate {
		t.Fatal(err)
	}
}

func TestExplicitOutageTakesPrecedence(t *testing.T) {
	trace := Trace{Format: "lk-trace-v1", Duration: 10000, Rows: []Point{
		{Row: result.Row{At: 1100, Kind: "network", Reason: "offline"}},
		{Row: result.Row{At: 1800, Kind: "reconnecting"}},
		{Row: result.Row{At: 7550, Kind: "reconnected", Duration: 5750}},
		{Row: result.Row{At: 5130, Kind: "network", Reason: "online"}},
	}}
	p, err := Derive(trace, Options{EstimateInterruptions: true})
	if err != nil {
		t.Fatal(err)
	}
	ref := p.Reference
	if ref.Reconnects != 1 || ref.ExplicitOutages != 1 || ref.Inferred != 0 || ref.Recovery != 5750 {
		t.Fatal(ref)
	}
	if len(p.Timeline) != 2 || p.Timeline[0].At != 3600 || p.Timeline[1].At != 7630 || !*p.Timeline[0].Signal || !p.Timeline[0].Up.Block || !p.Timeline[0].Down.Block || p.Timeline[1].Up.Block {
		t.Fatal(p.Timeline)
	}
}

func TestReconnectIsEvidenceOnly(t *testing.T) {
	trace := Trace{Format: "lk-trace-v1", Duration: 8000, Rows: []Point{
		{Row: result.Row{At: 1000, Kind: "signalReconnecting"}},
		{Row: result.Row{At: 7200, Kind: "reconnected", Duration: 6200}},
	}}
	if _, err := Derive(trace, Options{}); err == nil {
		t.Fatal("reconnect alone cannot reconstruct a network")
	}
	p, err := Derive(trace, Options{EstimateInterruptions: true})
	if err != nil || len(p.Timeline) != 2 || p.Reference.Inferred != 1 {
		t.Fatal(err)
	}
	if p.Timeline[0].Up != nil || p.Timeline[1].At-p.Timeline[0].At != 3100 || p.Timeline[0].Action != "" {
		t.Fatal(p.Timeline)
	}
}

func TestUpstreamSentDenominator(t *testing.T) {
	s := sample(2000, "sample", "client", 9)
	s.Dir = "up"
	s.Duration = 2000
	trace := Trace{Format: "lk-trace-v1", Duration: 300000, Rows: []Point{s}}
	p, err := Derive(trace, Options{})
	if err != nil || p.Peers[1].Role != "duplex" || p.Reference.PeakLoss != 10 || p.Reference.MissingMs != 298000 || p.Duration != 300000 {
		t.Fatal(p, err)
	}
	for _, change := range []func(*Trace){
		func(t *Trace) { t.Partial = true },
		func(t *Trace) { t.Duration = 300001 },
		func(t *Trace) { t.Rows[0].Lost = -1 },
	} {
		bad := trace
		bad.Rows = []Point{s}
		change(&bad)
		if _, err := Derive(bad, Options{}); err == nil {
			t.Fatal("accepted invalid evidence")
		}
	}
}

func TestProjectLogsPrivateAndScoped(t *testing.T) {
	raw := `{"room":"secret-room","peer":"new","joinId":"secret-join","at":1000010,"origin":"client","kind":"sample","packets":90,"lost":10,"dir":"down","id":"one","reason":"secret-token"}
{"room":"secret-room","peer":"new","joinId":"secret-join","at":1000010,"origin":"client","kind":"sample","packets":90,"lost":10,"dir":"down","id":"one"}
{"room":"secret-room","peer":"old","joinId":"secret-join","at":1000100,"origin":"client","kind":"network","reason":"offline"}
{"room":"secret-room","peer":"other","at":1000200,"origin":"client","kind":"network","reason":"online"}
{"room":"secret-room","peer":"old","joinId":"secret-join","at":1000900,"origin":"client","kind":"network","reason":"online"}
{"room":"other","peer":"old","joinId":"secret-join","at":1000300,"origin":"client","kind":"network","reason":"online"}
{"room":"secret-room","peer":"old","joinId":"secret-join","at":1002000,"origin":"client","kind":"network","reason":"offline"}`
	server := `{"ts":1000.6,"msg":"resuming RTC session","roomID":"secret-room","participantID":"old","info":"secret"}
{"ts":1000.8,"msg":"could not resume participant","roomID":"secret-room","participantID":"other"}`
	sel := Selector{"secret-room", "old", 1000000, 1002000}
	trace, err := Logs(sel, strings.NewReader(raw), strings.NewReader(server))
	if err != nil || len(trace.Rows) != 4 {
		t.Fatal(err, len(trace.Rows))
	}
	data, _ := json.Marshal(trace)
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "old") {
		t.Fatal("raw data leaked")
	}
	p, err := Derive(trace, Options{})
	if err != nil || p.Reference.ExplicitOutages != 1 || p.Reference.Reconnects != 1 {
		t.Fatal(p, err)
	}
	if _, err := Logs(sel, strings.NewReader("secret-invalid")); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestRecordedHandoffAndAdaptiveInterval(t *testing.T) {
	a := sample(250, "networkTrace", "client", 10)
	a.Duration = 250
	b := sample(500, "networkTrace", "client", 0)
	b.Duration = 250
	trace := Trace{Format: "lk-trace-v1", Duration: 10000, Rows: []Point{
		a, b, {Row: result.Row{Kind: "network", Reason: "wifi", At: 114}},
		{Row: result.Row{Kind: "network", Reason: "cellular", At: 1345}},
		{Row: result.Row{Kind: "network", Reason: "cellular", At: 1500}},
	}}
	p, err := Derive(trace, Options{Handoffs: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Reference.Step != 250 || p.Reference.Handoffs != 1 || p.Reference.PeakLoss != 10 {
		t.Fatal(p.Reference)
	}
	c := p.Timeline[len(p.Timeline)-1]
	if c.At != 3845 || c.Path[0] != "cellular" || c.Path[1] != "access" || !c.Rebind || c.Peer != "viewer" {
		t.Fatal(c)
	}
	p, err = Derive(trace, Options{Step: 1000})
	if err != nil || p.Reference.PeakLoss != 5.26 || p.Reference.Handoffs != 0 {
		t.Fatal(p.Reference, err)
	}
	if _, err = Derive(trace, Options{Step: 1}); err == nil {
		t.Fatal("invalid bucket accepted")
	}
}
