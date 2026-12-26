// Package runner creates a fresh SFU, packet network and browser for every trial.
package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"lk-network-lab/internal/network"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

type Build struct {
	Revision string
	Name     string
	SFU      string
	Browser  string
	Script   string
}
type Progress struct {
	Phase   string `json:"phase"`
	Elapsed int    `json:"elapsedMs"`
	Applied int    `json:"applied"`
}
type Notify func(Progress)

func Run(ctx context.Context, b Build, plan scenario.Plan, notify Notify) (*result.Run, error) {
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if notify == nil {
		notify = func(Progress) {}
	}
	notify(Progress{Phase: "starting"})
	script, err := os.ReadFile(b.Script)
	if err != nil {
		return nil, err
	}
	httpPort, udpPort, err := sfuPorts()
	if err != nil {
		return nil, err
	}
	f := network.New(plan)
	defer f.Close()
	relay, err := network.NewRelay(plan, f, udpPort)
	if err != nil {
		return nil, err
	}
	defer relay.Close()
	dst := fmt.Sprintf("127.0.0.1:%d", httpPort)
	gates := map[string]*network.Gate{}
	for _, p := range plan.Peers {
		g, err := network.NewGate(dst)
		if err != nil {
			return nil, err
		}
		gates[p.ID] = g
		defer g.Close()
	}
	refresh := func() {
		for id, g := range gates {
			g.Block(f.SignalBlocked(id))
		}
	}
	secret := nonce()
	s, closeSession, err := newSession(plan, gates, relay, script, secret)
	if err != nil {
		return nil, err
	}
	defer closeSession()
	sfu, err := launchSFU(b.SFU, httpPort, udpPort, s, secret)
	if err != nil {
		return nil, err
	}
	defer sfu.close()
	wait := time.NewTimer(12 * time.Second)
	defer wait.Stop()
	for {
		conn, err := net.DialTimeout("tcp4", dst, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-sfu.done:
			return nil, sfu.failure("temporary SFU failed to start")
		case <-wait.C:
			return nil, errors.New("waiting for temporary SFU timed out")
		case <-time.After(100 * time.Millisecond):
		}
	}
	notify(Progress{Phase: "connecting"})
	browser, stop, err := launchBrowser(b.Browser, s.url+"/")
	if err != nil {
		return nil, err
	}
	defer stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-browser.done:
		return nil, browser.failure("browser exited before first frame")
	case <-sfu.done:
		return nil, sfu.failure("SFU exited during setup")
	case err := <-s.failure:
		return nil, err
	case <-time.After(40 * time.Second):
		return nil, fmt.Errorf("first-frame timeout: %d clients reported, %d relay directions active", len(s.snapshot()), len(f.Snapshot(false).Peers))
	case <-s.ready:
	}
	// Prove all participants used the data path before introducing any faults.
	traffic := f.Snapshot(false)
	for _, p := range plan.Peers {
		for _, d := range []string{"up", "down"} {
			if traffic.Peers[p.ID+"/"+d].Packets == 0 {
				return nil, fmt.Errorf("missing %s %s relay traffic", p.ID, d)
			}
		}
	}
	begin := time.Now()
	trial := &result.Run{ID: nonce()[:16], Build: b.Name, Revision: b.Revision, Browser: filepath.Base(b.Browser), Plan: plan, Fingerprint: plan.Fingerprint(), Start: begin.UnixMilli(), Applied: []result.Change{}, Warnings: []string{}}
	s.start(trial.Start)
	f.Start(plan)
	refresh()
	notify(Progress{Phase: "running"})
	next, at := 0, 1000
	elapsed := func() int { return int(time.Since(begin).Milliseconds()) }
	for {
		now := elapsed()
		for next < len(plan.Timeline) && plan.Timeline[next].At <= now {
			change := plan.Timeline[next]
			f.Apply(change)
			refresh()
			applied := result.Change{Index: next, Applied: elapsed()}
			if change.Rebind {
				applied.Rebound, err = relay.Rebind(change.Peer)
				if err != nil {
					return nil, err
				}
			}
			s.apply(change)
			trial.Applied = append(trial.Applied, applied)
			next++
		}
		if now >= at || now >= plan.Duration {
			trial.Windows = append(trial.Windows, result.Interval{At: now, Traffic: f.Snapshot(true), Clients: s.snapshot()})
			notify(Progress{Phase: "running", Elapsed: now, Applied: next})
			at = now + 1000
		}
		if now >= plan.Duration {
			break
		}
		target := min(plan.Duration, at)
		if next < len(plan.Timeline) {
			target = min(target, plan.Timeline[next].At)
		}
		select {
		case <-time.After(time.Until(begin.Add(time.Duration(target) * time.Millisecond))):
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-sfu.done:
			return nil, sfu.failure("SFU exited during test")
		case <-browser.done:
			return nil, browser.failure("browser exited during test")
		case err := <-s.failure:
			return nil, err
		}
	}
	trial.End = time.Now().UnixMilli()
	notify(Progress{Phase: "draining", Elapsed: plan.Duration, Applied: next})
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
	case <-time.After(7 * time.Second):
		return nil, errors.New("browser did not flush telemetry")
	case err := <-s.failure:
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(750 * time.Millisecond):
	}
	s.finish(trial)
	return trial, nil
}
