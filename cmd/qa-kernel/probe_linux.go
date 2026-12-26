//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"net"
	"time"
)

// This calibration stream exists only inside the disposable test topology.
// A short echo measures RTT, and the fixed-size downlink carries a sequence.
// No tester data, capture file or arbitrary remote address is accepted.
const payload = 1200

func (t *trialState) probes() (func(), error) {
	rate := t.q.ProbeKbps
	if rate == 0 {
		return func() {}, nil
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(serverIP), Port: 27883})
	if err != nil {
		return nil, err
	}
	type registration struct {
		address *net.UDPAddr
		index   byte
		stamp   uint64
	}
	clients := make(chan registration, 24)
	go func() {
		var buf [16]byte
		for {
			n, addr, err := server.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			if n == 9 && int(buf[8]) < len(t.q.Scenario.Peers) && t.q.Scenario.Peers[buf[8]].Role != "publisher" {
				_, _ = server.WriteToUDP(buf[:n], addr)
				select {
				case clients <- registration{addr, buf[8], binary.BigEndian.Uint64(buf[:8])}:
				default:
				}
			}
		}
	}()
	go func() {
		type flow struct {
			registration
			seen time.Time
			seq  uint64
		}
		// The receiver keeps its sequence space across NAT changes. A late
		// heartbeat from the old path must not move it back or duplicate load.
		active := make([]flow, len(t.q.Scenario.Peers))
		tick := time.NewTicker(time.Second * (payload * 8) / time.Duration(rate*1000))
		defer tick.Stop()
		var data [payload]byte
		for {
			select {
			case <-t.ctx.Done():
				return
			case reg := <-clients:
				f := &active[reg.index]
				if reg.stamp > f.stamp {
					f.registration = reg
					f.seen = time.Now()
				}
			case now := <-tick.C:
				for i := range active {
					f := &active[i]
					if f.address == nil || now.Sub(f.seen) > 3*time.Second {
						continue
					}
					f.seq++
					binary.BigEndian.PutUint64(data[:], f.seq)
					if _, err := server.WriteToUDP(data[:], f.address); err != nil {
						return
					}
				}
			}
		}
	}()
	return func() { server.Close() }, nil
}
func (m *meter) probe(ctx context.Context, index byte) {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP(serverIP), Port: 27883})
	if err != nil {
		return
	}
	defer conn.Close()
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		var data [9]byte
		data[8] = index
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				binary.BigEndian.PutUint64(data[:], uint64(now.UnixMicro()))
				if _, err := conn.Write(data[:]); err != nil {
					return
				}
			}
		}
	}()
	var buf [payload]byte
	var highest, unique uint64
	seen := make(map[uint64]bool)
	for {
		n, err := conn.Read(buf[:])
		if err != nil {
			return
		}
		id := binary.BigEndian.Uint64(buf[:8])
		m.Lock()
		v := &m.value
		switch n {
		case 9:
			v.RTT = (time.Now().UnixMicro() - int64(id) + 500) / 1000
		case payload:
			v.ProbePackets++
			v.ProbeBytes += payload
			if seen[id] {
				v.ProbeDuplicates++
			} else {
				if id < highest {
					v.ProbeReordered++
				}
				unique++
				seen[id] = true
				highest = max(highest, id)
				v.ProbeHoles = int64(highest - unique)
			}
		}
		m.Unlock()
	}
}
