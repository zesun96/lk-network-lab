package qa

import (
	"testing"

	"lk-network-lab/internal/traffic"
)

func TestReconcileRoomCounts(t *testing.T) {
	r := traffic.Report{Plan: traffic.Plan{Rooms: 2, Peers: 2}, Rooms: []string{"A", "B"}}
	data := []traffic.RoomReport{
		{Room: "A", Peers: 3, Up: 1, Down: 1, Origin: "sfu"},
		{Room: "B", Peers: 1, Up: 2, Down: 2, Origin: "sfu"},
		{Room: "other", Peers: 50, Up: 1, Down: 1, Origin: "sfu"},
	}
	reconcileRooms(&r, data, false)
	if r.ObserverRooms != 0 || r.ObserverPeers != 4 || len(r.Observed) != 2 {
		t.Fatal("overcounted room")
	}
	data[0].Peers = 2
	data[1].Peers = 2
	data[1].Origin = "client"
	reconcileRooms(&r, data, true)
	if r.ObserverRooms != 1 || !r.ObserverPartial {
		t.Fatal("untrusted count")
	}
	data[1].Origin = "sfu"
	reconcileRooms(&r, append(data, data[0]), false)
	if r.ObserverRooms != 2 || r.ObserverPeers != 4 || r.ObserverPartial {
		t.Fatal("missing valid rooms")
	}
}
