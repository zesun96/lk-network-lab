//go:build linux

package physnet

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"syscall"
	"testing"

	"lk-network-lab/internal/scenario"
)

// TestIsolatedBurstLoss exercises the actual tc arguments on loopback in
// an empty disposable namespace. Compare received sequences to queue drops
// so socket overflow cannot masquerade as programmed loss.
func TestIsolatedBurstLoss(t *testing.T) {
	isolated(t)
	netCmd(t, "ip link set dev lo up")
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	socket, err := listener.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	sender, err := net.DialUDP("udp4", nil, listener.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	const packets = 40000
	var previous uint64
	op := "add"
	for _, p := range []scenario.Profile{{}, {Loss: 3, Burst: 2}, {Loss: 9, Burst: 4}, {}, {Block: true}, {}} {
		if _, err = command(t.Context(), "tc", netem("lo", op, p)...); err != nil {
			t.Fatal(err)
		}
		op = "change"
		received := make([]bool, packets)
		var buf [4]byte
		for start := 0; start < packets; start += 32 {
			for n := start; n < start+32; n++ {
				binary.BigEndian.PutUint32(buf[:], uint32(n))
				if _, err := sender.Write(buf[:]); err != nil {
					t.Fatal(err)
				}
			}
			var readErr error
			err = socket.Read(func(fd uintptr) bool {
				for {
					n, _, e := syscall.Recvfrom(int(fd), buf[:], syscall.MSG_DONTWAIT)
					if errors.Is(e, syscall.EAGAIN) {
						return true
					}
					if errors.Is(e, syscall.EINTR) {
						continue
					}
					if e != nil || n != len(buf) {
						readErr = errors.New("invalid loopback datagram")
						return true
					}
					received[binary.BigEndian.Uint32(buf[:])] = true
				}
			})
			if err != nil || readErr != nil {
				t.Fatal(err, readErr)
			}
		}
		var lost, runs int
		for i, ok := range received {
			if !ok {
				lost++
				if i == 0 || received[i-1] {
					runs++
				}
			}
		}
		out, err := command(t.Context(), "tc", "-s", "-j", "qdisc", "show", "dev", "lo")
		var stats []qdisc
		if err != nil || json.Unmarshal(out, &stats) != nil || len(stats) != 1 || stats[0].Drops-previous != uint64(lost) {
			t.Fatalf("unexpected counter for %d missing packets: %s %v", lost, out, err)
		}
		previous = stats[0].Drops
		rate := float64(lost) * 100 / packets
		mean := float64(lost) / float64(max(1, runs))
		t.Logf("target %.1f%% burst %d blocked %t: %d/%d dropped (%.3f%%), mean run %.2f", p.Loss, p.Burst, p.Block, lost, packets, rate, mean)
		if p.Burst > 1 {
			if math.Abs(rate-p.Loss) > p.Loss*0.3 || math.Abs(mean-float64(p.Burst)) > float64(p.Burst)*0.25 {
				t.Error("observed distribution outside tolerance")
			}
		} else if p.Block && lost != packets || !p.Block && lost != 0 {
			t.Error("loss leaked across a profile change")
		}
	}
	netCmd(t, "tc qdisc del dev lo root")
}
