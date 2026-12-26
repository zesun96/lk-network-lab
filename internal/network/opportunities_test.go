package network

import (
	"testing"
	"time"

	"lk-network-lab/internal/scenario"
)

func TestTimedDelivery(t *testing.T) {
	origin := time.Unix(165, 0)
	var l lane
	p := scenario.Profile{Opportunities: &scenario.Opportunities{Times: []int{10, 10, 30, 50}, Period: 50}, Queue: 100}
	l.changeAt(p, origin)
	check := func(at, size, want int, ok bool) {
		t.Helper()
		got, pass := l.departure(origin.Add(time.Duration(at)*ms), size)
		if pass != ok || pass && got.Sub(origin) != time.Duration(want)*ms {
			t.Fatalf("at %d, size %d: %s, %t", at, size, got.Sub(origin), pass)
		}
	}
	check(0, 800, 10, true)
	check(1, 1500, 10, true)
	check(1, 701, 30, true)
	check(35, 50, 50, true)
	check(50, 1450, 50, true)
	check(50, 1, 60, true)
	check(130, 1500, 130, true)
	check(131, 1500, 150, true)
	// A late packet cannot consume bytes that expired in an idle period.
	check(401, 3100, 430, true)
	p.Opportunities = &scenario.Opportunities{Times: []int{20, 70}}
	p.Queue = 25
	l.changeAt(p, origin)
	check(0, 1800, 0, false)
	check(10, 1400, 20, true)
	check(46, 1500, 70, true)
	check(47, 1, 0, false)
	if l.count.Exhausted != 1 || l.count.Overflow != 1 {
		t.Fatal(l.count)
	}
}
func TestResetDropsPrivateState(t *testing.T) {
	p := scenario.Base("slot", 6000)
	f := New(p)
	defer f.Close()
	f.Apply(scenario.Change{Link: "wifi", Down: &scenario.Profile{Delay: 3000}, Signal: scenario.Bool(true)})
	f.Send("viewer", "down", 700, func() { t.Error("retired packet escaped") })
	f.ResetPeer("viewer", "wifi", []string{"wifi"})
	if f.SignalBlocked("viewer") || f.Snapshot(false).Links["wifi/down"].Packets != 0 || f.Snapshot(false).Peers["viewer/down"].Bytes != 0 {
		t.Fatal("stale slot state")
	}
}
