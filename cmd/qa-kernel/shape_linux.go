//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/scenario"
)

func key(h kernel.Hop, up bool) string {
	if up {
		return h.ID + "/up"
	}
	return h.ID + "/down"
}
func (t *trialState) readQueue(h kernel.Hop, up bool) error {
	dir := h.Down
	if up {
		dir = h.Up
	}
	if !t.queues[dir] {
		return nil
	}
	b, err := t.exec("/usr/sbin/tc", []string{"-n", dir.Namespace, "-j", "-s", "qdisc", "show", "dev", dir.Interface}, "")
	if err != nil {
		return err
	}
	var list []struct {
		Handle                string
		Kind                  string
		Packets, Bytes, Drops int64
	}
	if err = json.Unmarshal(b, &list); err != nil {
		return err
	}
	for _, q := range list {
		if q.Handle != "20:" || q.Kind != "netem" {
			continue
		}
		name := key(h, up)
		c := t.result.Links[name]
		c.Packets += q.Packets
		c.Bytes += q.Bytes
		c.Drops += q.Drops
		t.result.Links[name] = c
		return nil
	}
	return errors.New("no media qdisc counter for " + h.ID)
}
func (t *trialState) queue(h kernel.Hop, up bool, p scenario.Profile) error {
	dir := h.Down
	seed := t.q.Scenario.Seed + int64(h.Index)*2
	if up {
		dir = h.Up
		seed++
	}
	if err := t.readQueue(h, up); err != nil {
		return err
	}
	settings := kernel.QueuePlan(h, up, p, t.q.TCP, seed, t.queues[dir])
	if _, err := t.exec("/usr/sbin/tc", []string{"-n", dir.Namespace, "-b", "-"}, settings); err != nil {
		return err
	}
	t.queues[dir] = true
	return nil
}
func (t *trialState) readFirewall(h kernel.Hop) error {
	if !t.wall[h.Index] {
		return nil
	}
	v, err := t.counters(h.Up.Namespace, "partition")
	if err != nil {
		return err
	}
	if len(v) != 4 {
		return errors.New("no directional firewall counters")
	}
	l := t.links[h.Index-1]
	for i, up := range []bool{true, false} {
		if up && !l.Up.Block || !up && !l.Down.Block {
			continue
		}
		name := key(h, up)
		c := t.result.Links[name]
		c.Blocked += v[i]
		t.result.Links[name] = c
	}
	if t.result.SignalDrops == nil {
		t.result.SignalDrops = map[string]int64{}
	}
	if l.Signal {
		t.result.SignalDrops[h.ID] += v[2] + v[3]
	}
	return nil
}

func (t *trialState) partition(h kernel.Hop, l scenario.Link) error {
	if err := t.readFirewall(h); err != nil {
		return err
	}
	drop := func(on bool) string {
		if on {
			return "drop"
		}
		return "accept"
	}
	proto, ports := "udp", "27882-27883"
	if t.q.TCP {
		proto, ports = "tcp", "27881"
	}
	script := fmt.Sprintf(`table ip partition {
 chain qa_forward { type filter hook forward priority filter;
 oifname "wan" %s dport %s counter %s
 iifname "wan" %s sport %s counter %s
 oifname "wan" tcp dport 27880 counter %s
 iifname "wan" tcp sport 27880 counter %s
 }
}
`, proto, ports, drop(l.Up.Block), proto, ports, drop(l.Down.Block), drop(l.Signal), drop(l.Signal))
	if t.wall[h.Index] {
		script = "delete table ip partition\n" + script
	}
	if err := t.nft(h.Up.Namespace, script); err != nil {
		return err
	}
	t.wall[h.Index] = true
	return nil
}

func (t *trialState) change(e scenario.Change) error {
	if e.Link == "" {
		for i, p := range t.q.Scenario.Peers {
			if e.Peer != p.ID {
				continue
			}
			n := t.active[i]
			if len(e.Path) > 0 {
				n = t.tree.Index(e.Path[0])
			}
			return t.activate(i, n)
		}
		return errors.New("missing endpoint")
	}
	h := t.tree.Hops[t.tree.Index(e.Link)-1]
	current := &t.links[h.Index-1]
	next := *current
	if e.Up != nil {
		next.Up = *e.Up
	}
	if e.Down != nil {
		next.Down = *e.Down
	}
	if e.Signal != nil {
		next.Signal = *e.Signal
	}
	if next.Signal != current.Signal || next.Up.Block != current.Up.Block || next.Down.Block != current.Down.Block {
		if err := t.partition(h, next); err != nil {
			return err
		}
	}
	if e.Up != nil && *e.Up != current.Up {
		if err := t.queue(h, true, next.Up); err != nil {
			return err
		}
	}
	if e.Down != nil && *e.Down != current.Down {
		if err := t.queue(h, false, next.Down); err != nil {
			return err
		}
	}
	*current = next
	return nil
}
