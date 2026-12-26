//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/traffic"
)

type observations struct {
	sync.Mutex
	samples    int
	nacks, rtx int64
}

func (s *observations) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var rows []struct {
		Kind, Source string
		RTX, Nacks   int64
	}
	if r.Method != "POST" || r.URL.Path != "/api/ingest" || json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&rows) != nil {
		w.WriteHeader(400)
		return
	}
	s.Lock()
	for _, v := range rows {
		if v.Kind == "sample" && v.Source == "camera" {
			s.samples++
			s.nacks += v.Nacks
			s.rtx += v.RTX
		}
	}
	s.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
func (t *trialState) launchSFU() (traffic.Target, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return traffic.Target{}, err
	}
	target := traffic.Target{URL: "http://" + serverIP + ":27880", Key: "trialkey", Secret: hex.EncodeToString(secret[:])}
	tcp := 0
	if t.q.TCP {
		tcp = 27881
	}
	config := fmt.Sprintf(`port: 27880
bind_addresses: ["%s"]
rtc:
  node_ip: %s
  use_external_ip: false
  udp_port: 27882
  tcp_port: %d
  force_tcp: %t
  ips:
    includes: ["%s/32"]
  stun_servers: ["%s:27882"]
keys:
  %s: %s
logging:
  level: error
`, serverIP, serverIP, tcp, t.q.TCP && !t.q.Fallback, serverIP, serverIP, target.Key, target.Secret)
	c := child(t.ctx, "", root+"/qa-sfu")
	c.Env = append(c.Env, "LIVEKIT_CONFIG="+config, "OBSERVER_URL=http://127.0.0.1:27990", "OBSERVER_INGEST_KEY="+target.Secret)
	if err := c.Start(); err != nil {
		return target, err
	}
	t.server = c
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	deadline := time.NewTimer(14 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-deadline.C:
			return target, errors.New("isolated SFU did not become ready")
		case <-done:
			return target, errors.New("isolated SFU exited during setup")
		case <-t.ctx.Done():
			return target, t.ctx.Err()
		case <-time.After(100 * time.Millisecond):
			if conn, err := net.DialTimeout("tcp4", serverIP+":27880", 150*time.Millisecond); err == nil {
				conn.Close()
				return target, nil
			}
		}
	}
}

type client struct {
	sync.Mutex
	cmd    *exec.Cmd
	last   kernel.Endpoint
	exited bool
}

func (t *trialState) launchClients(target traffic.Target) error {
	for i, p := range t.q.Scenario.Peers {
		config, _ := json.Marshal(clientConfig{Peer: p, Target: target, Probe: t.q.ProbeKbps > 0, Index: byte(i)})
		c := child(t.ctx, endpointNS(i), runner, "-role", "endpoint")
		c.Stdin = bytes.NewReader(config)
		out, err := c.StdoutPipe()
		if err != nil {
			return err
		}
		if err = c.Start(); err != nil {
			return err
		}
		u := &client{cmd: c, last: kernel.Endpoint{ID: p.ID, State: "joining"}}
		t.clients = append(t.clients, u)
		go func() {
			d := json.NewDecoder(out)
			for {
				var v kernel.Endpoint
				if d.Decode(&v) != nil {
					break
				}
				u.Lock()
				u.last = v
				u.Unlock()
			}
			_ = c.Wait()
			u.Lock()
			u.exited = true
			u.Unlock()
		}()
	}
	return nil
}

func (t *trialState) snapshot(ms int64) (kernel.Interval, bool, error) {
	r := kernel.Interval{At: ms}
	ready := true
	for i, u := range t.clients {
		p := t.q.Scenario.Peers[i]
		u.Lock()
		v, exited := u.last, u.exited
		u.Unlock()
		if exited {
			return r, false, fmt.Errorf("isolated endpoint %s stopped", p.ID)
		}
		if v.State != "connected" || p.Role != "subscriber" && !v.Published || p.Role != "publisher" && (v.Packets == 0 || t.q.ProbeKbps > 0 && v.ProbePackets == 0) {
			ready = false
		}
		r.Clients = append(r.Clients, v)
	}
	return r, ready, nil
}

func (t *trialState) warm() error {
	ctx, cancel := context.WithTimeout(t.ctx, 23*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return errors.New("first media or transport validation timed out")
		case <-time.After(150 * time.Millisecond):
			_, ready, err := t.snapshot(0)
			if err != nil {
				return err
			}
			if ready {
				for i := range t.active {
					if err := t.readMapping(i); err != nil {
						return err
					}
					if t.result.Mappings[i].Packets == 0 {
						return errors.New("media bypassed the expected gateway")
					}
				}
				return nil
			}
		}
	}
}
func (t *trialState) measure() error {
	r := &t.result
	p := t.q.Scenario
	start := time.Now()
	r.Started = start.UnixMilli()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	sample := func() error {
		x, _, err := t.snapshot(time.Since(start).Milliseconds())
		if err == nil {
			r.Windows = append(r.Windows, x)
		}
		return err
	}
	if err := sample(); err != nil {
		return err
	}
	for _, l := range p.Links {
		if err := t.change(scenario.Change{Link: l.ID, Up: &l.Up, Down: &l.Down, Signal: &l.Signal}); err != nil {
			return err
		}
	}
	for n := 0; n <= len(p.Timeline); n++ {
		at := p.Duration
		if n < len(p.Timeline) {
			at = p.Timeline[n].At
		}
		timer := time.NewTimer(time.Until(start.Add(time.Duration(at) * time.Millisecond)))
	wait:
		for {
			select {
			case <-t.ctx.Done():
				timer.Stop()
				return t.ctx.Err()
			case <-tick.C:
				if err := sample(); err != nil {
					timer.Stop()
					return err
				}
			case <-timer.C:
				break wait
			}
		}
		if n == len(p.Timeline) {
			break
		}
		a := kernel.Applied{Index: n, Planned: at, Sent: time.Since(start).Milliseconds()}
		if a.Sent >= int64(p.Duration) {
			return errors.New("network action missed the measurement window")
		}
		if err := t.change(p.Timeline[n]); err != nil {
			return err
		}
		a.Done = time.Since(start).Milliseconds()
		r.Applied = append(r.Applied, a)
	}
	return sample()
}

func (t *trialState) finish() error {
	if t.q.Fallback {
		t.result.UDPAttempts = map[string]int64{}
		for i, p := range t.q.Scenario.Peers {
			vals, err := t.counters(gateway(i), "qa")
			if err != nil {
				return err
			}
			if len(vals) != 1 {
				return errors.New("missing blocked UDP evidence")
			}
			t.result.UDPAttempts[p.ID] = vals[0]
			if vals[0] == 0 {
				t.result.Warnings = append(t.result.Warnings, p.ID+": TCP selected without an observed UDP attempt")
			}
		}
	}
	for _, h := range t.tree.Hops {
		if err := t.readFirewall(h); err != nil {
			return err
		}
		for _, up := range []bool{true, false} {
			if err := t.readQueue(h, up); err != nil {
				return err
			}
		}
	}
	for i := range t.active {
		if err := t.readMapping(i); err != nil {
			return err
		}
	}
	for _, u := range t.clients {
		_ = u.cmd.Process.Kill()
	}
	// Allow the final SFU analytics batch to arrive on the private loopback.
	select {
	case <-time.After(1200 * time.Millisecond):
	case <-t.ctx.Done():
		return t.ctx.Err()
	}
	t.stats.Lock()
	t.result.SFUSamples = t.stats.samples
	t.result.Nacks = t.stats.nacks
	t.result.RTX = t.stats.rtx
	t.stats.Unlock()
	if t.result.SFUSamples == 0 {
		t.result.Warnings = append(t.result.Warnings, "No SFU camera samples received during this window.")
	}
	for _, m := range t.result.Mappings {
		if m.Packets == 0 {
			return errors.New("an expected SFU mapping was not observed")
		}
	}
	return nil
}

func (t *trialState) run() error {
	if err := t.topology(); err != nil {
		return err
	}
	for _, h := range t.tree.Hops {
		t.links[h.Index-1] = scenario.Link{ID: h.ID}
		for _, up := range []bool{true, false} {
			if err := t.queue(h, up, scenario.Profile{}); err != nil {
				return err
			}
		}
	}
	httpd := &http.Server{Handler: &t.stats, ReadHeaderTimeout: 3 * time.Second}
	l, err := net.Listen("tcp4", "127.0.0.1:27990")
	if err != nil {
		return err
	}
	go httpd.Serve(l)
	defer httpd.Close()
	stop, err := t.probes()
	if err != nil {
		return err
	}
	defer stop()
	target, err := t.launchSFU()
	if err != nil {
		return err
	}
	defer t.server.Process.Kill()
	if err := t.launchClients(target); err != nil {
		return err
	}
	if err := t.warm(); err != nil {
		return err
	}
	if err := t.measure(); err != nil {
		return err
	}
	return t.finish()
}
