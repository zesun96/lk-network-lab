package main

import (
	"testing"
	"time"
)

func TestCountersSurviveOnlyTheSameGrant(t *testing.T) {
	c := new(counters).forCall("first")
	c.receive(time.Unix(1, 0))
	c.failedPoll()
	c.pause()
	c = c.forCall("first")
	c.receive(time.Unix(10, 0))
	h := c.snapshot(time.Unix(10, 0))
	if h.Longest != 9000 || h.Missed != 1 || h.Reconnects != 1 || h.Received != 2 || h.Joined {
		t.Fatalf("counter reset on rejoin: %+v", h)
	}
	for _, id := range []string{"second", ""} {
		n := c.forCall(id).snapshot(time.Unix(11, 0))
		if n.Call != id || n.Received != 0 || n.Gap != 0 || n.Longest != 0 || n.Reconnects != 0 || n.Missed != 0 {
			t.Fatal("metrics crossed call boundary")
		}
	}
}

func TestPacketGaps(t *testing.T) {
	c := new(counters)
	zero := time.Unix(0, 0)
	if c.snapshot(zero).Longest != 0 {
		t.Fatal("reported a gap before the first packet")
	}
	c.receive(zero)
	c.receive(zero.Add(20 * time.Millisecond))
	if s := c.snapshot(zero.Add(2520 * time.Millisecond)); s.Gap != 2500 || s.Longest != 2500 || s.Received != 2 {
		t.Fatalf("gap in progress: %+v", s)
	}
	c.receive(zero.Add(2620 * time.Millisecond))
	c.receive(zero.Add(2640 * time.Millisecond))
	if s := c.snapshot(zero.Add(2645 * time.Millisecond)); s.Longest != 2600 || s.Gap != 5 || s.Received != 4 {
		t.Fatalf("recovered gap: %+v", s)
	}
}
