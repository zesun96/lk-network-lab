package network

import (
	"math/rand/v2"
	"net"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"lk-network-lab/internal/scenario"
)

func TestSeededBurstLoss(t *testing.T) {
	makeLane := func() *lane {
		return &lane{profile: scenario.Profile{Loss: 10, Burst: 4}, random: rand.New(rand.NewPCG(88, 2))}
	}
	a, b := makeLane(), makeLane()
	n, burst := 0, 0
	for i := 0; i < 100000; i++ {
		drop := a.drop()
		if drop != b.drop() {
			t.Fatal("different seeded drops")
		}
		if drop {
			n++
			burst++
		} else {
			if burst%4 != 0 {
				t.Fatal("broken burst")
			}
			burst = 0
		}
	}
	if n < 9300 || n > 10700 {
		t.Fatalf("unexpected observed loss %d", n)
	}
}

func TestQueueSerializesBeforeJitter(t *testing.T) {
	now := time.Unix(12, 0)
	l := lane{profile: scenario.Profile{Delay: 20, Rate: 80, Queue: 150}}
	for _, delay := range []int{120, 220} {
		at, ok := l.departure(now, 1000)
		if !ok || at.Sub(now) != time.Duration(delay)*ms {
			t.Fatal(at, ok)
		}
	}
	if _, ok := l.departure(now, 1000); ok || l.count.Overflow != 1 {
		t.Fatal("finite queue allowed a third packet")
	}
	l.change(scenario.Profile{})
	at, ok := l.departure(now, 1000)
	if !ok || at != now {
		t.Fatal("stale queue after recovery")
	}
}

func TestSharedPartitionAndControl(t *testing.T) {
	p := scenario.Presets()[5]
	f := New(p)
	defer f.Close()
	f.Start(p)
	f.Apply(scenario.Change{Link: "branch", Down: &scenario.Profile{Block: true}, Signal: scenario.Bool(true)})
	sent := make(chan string, 8)
	send := func(id, dir string) { f.Send(id, dir, 100, func() { sent <- id + "/" + dir }) }
	for _, id := range []string{"viewer", "colleague", "control"} {
		send(id, "down")
	}
	send("viewer", "up")
	if !f.SignalBlocked("viewer") || !f.SignalBlocked("colleague") || f.SignalBlocked("control") {
		t.Fatal("wrong partition scope")
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case s := <-sent:
			got[s] = true
		case <-time.After(time.Second):
			t.Fatal("delivery timed out")
		}
	}
	if !got["control/down"] || !got["viewer/up"] {
		t.Fatal(got)
	}
	s := f.Snapshot(true)
	if s.Links["branch/down"].Blocked != 2 || s.Links["wifi/down"].Packets != 0 || s.Links["branch/up"].Packets != 1 {
		t.Fatal(s)
	}
	if f.Snapshot(false).Links["branch/down"].Blocked != 0 {
		t.Fatal("interval not reset")
	}
	f.Apply(scenario.Change{Peer: "viewer", Path: []string{"independent"}})
	if f.SignalBlocked("viewer") || !f.SignalBlocked("colleague") {
		t.Fatal("bad path update")
	}
	send("viewer", "down")
	select {
	case v := <-sent:
		if v != "viewer/down" {
			t.Fatal(v)
		}
	case <-time.After(time.Second):
		t.Fatal("path not restored")
	}
}

func TestPartitionInvalidatesQueuedPackets(t *testing.T) {
	p := scenario.Base("test", 5000)
	p.Links[1].Down.Delay = 25
	f := New(p)
	defer f.Close()
	f.Start(p)
	sent := make(chan int, 2)
	f.Send("viewer", "down", 100, func() { sent <- 1 })
	f.Apply(scenario.Change{Link: "wifi", Down: &scenario.Profile{Block: true}})
	f.Apply(scenario.Change{Link: "wifi", Down: &scenario.Profile{Delay: 55}})
	f.Send("viewer", "down", 100, func() { sent <- 2 })
	select {
	case n := <-sent:
		if n != 2 {
			t.Fatal("stale media after partition")
		}
	case <-time.After(time.Second):
		t.Fatal("no packet")
	}
}

func TestActualLoopbackRelayRebind(t *testing.T) {
	p := scenario.Base("relay", 5000)
	f := New(p)
	defer f.Close()
	sfu, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
	if err != nil {
		t.Fatal(err)
	}
	defer sfu.Close()
	target := sfu.LocalAddr().(*net.UDPAddr)
	relay, err := NewRelay(p, f, target.Port)
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	cfg := turn.AllocateListenerConfig{Network: "udp4", UserID: "viewer"}
	conn, _, err := relay.AllocatePacketConn(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.WriteTo([]byte{1}, &net.UDPAddr{IP: loopback, Port: 1}); err == nil {
		t.Fatal("other target allowed")
	}
	var before int
	for i := 0; i < 2; i++ {
		if i > 0 {
			if changed, err := relay.Rebind("viewer"); changed != 1 || err != nil {
				t.Fatal(changed, err)
			}
		}
		if _, err = conn.WriteTo([]byte("test"), target); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		sfu.SetReadDeadline(time.Now().Add(time.Second))
		n, addr, err := sfu.ReadFromUDP(buf)
		if err != nil || addr.Port == before || string(buf[:n]) != "test" {
			t.Fatal(addr, err)
		}
		before = addr.Port
		if _, err = sfu.WriteToUDP([]byte("echo"), addr); err != nil {
			t.Fatal(err)
		}
		received := make(chan string, 1)
		go func() { var msg [32]byte; n, _, _ := conn.ReadFrom(msg[:]); received <- string(msg[:n]) }()
		select {
		case s := <-received:
			if s != "echo" {
				t.Fatal(s)
			}
		case <-time.After(time.Second):
			t.Fatal("relay receive timeout")
		}
	}
}
