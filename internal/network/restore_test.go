package network

import (
	"testing"

	"lk-network-lab/internal/scenario"
)

func TestRestoreLinkClearsOnlyAffectedQueues(t *testing.T) {
	p := scenario.Base("restore", 3000)
	for i := range p.Links {
		p.Links[i].Down.Delay = 3000
		p.Links[i].Signal = true
	}
	f := New(p)
	defer f.Close()
	f.Start(p)
	for _, u := range p.Peers {
		f.Send(u.ID, "down", 100, func() {})
	}
	f.RestoreLink("wifi")
	if f.SignalBlocked("viewer") || !f.SignalBlocked("sender") || f.Snapshot(false).Links["wifi/down"].Packets != 1 {
		t.Fatal("isolation or counters lost")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.q) != 1 || f.q[0].peer != "sender" || f.lanes["wifi/down"].profile.Delay != 0 {
		t.Fatal("restore lost unrelated traffic or left an expired packet")
	}
}
