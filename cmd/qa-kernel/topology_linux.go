//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/scenario"
)

const serverIP = "10.235.0.2"

type trialState struct {
	ctx           context.Context
	q             kernel.Request
	tree          kernel.Tree
	result        kernel.Result
	links         []scenario.Link
	active, epoch []int
	queues        map[kernel.Direction]bool
	wall          map[int]bool
	clients       []*client
	server        *exec.Cmd
	stats         observations
}

func newTrial(ctx context.Context, q kernel.Request, tree kernel.Tree) *trialState {
	n := len(q.Scenario.Peers)
	return &trialState{ctx: ctx, q: q, tree: tree,
		result: kernel.Result{Tree: tree, Warnings: tree.Warnings, Links: map[string]kernel.Count{}, Fingerprint: q.Scenario.Fingerprint()},
		links:  append([]scenario.Link(nil), q.Scenario.Links...), active: make([]int, n), epoch: make([]int, n), queues: map[kernel.Direction]bool{}, wall: map[int]bool{}}
}

func node(i int) string           { return fmt.Sprintf("lkn%d", i) }
func gateway(i int) string        { return fmt.Sprintf("lkg%d", i) }
func endpointNS(i int) string     { return fmt.Sprintf("lkc%d", i) }
func linkIP(i, host int) string   { return fmt.Sprintf("10.233.%d.%d", i, host) }
func deviceIP(i, host int) string { return fmt.Sprintf("10.234.%d.%d", i, host) }
func via(i int) string            { return fmt.Sprintf("w%d", i) }

// Only generated interface names, addresses and numeric settings enter argv.
// There is no shell, and scenario strings are never interpolated in commands.
func (t *trialState) exec(path string, args []string, input string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(t.ctx, 4*time.Second)
	defer cancel()
	c := command(ctx, path, args...)
	if input != "" {
		c.Stdin = strings.NewReader(input)
	}
	b, err := c.Output()
	if err != nil {
		reason := err.Error()
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			reason = strings.TrimSpace(string(ee.Stderr[:min(290, len(ee.Stderr))]))
		}
		return nil, fmt.Errorf("%s %s: %s", path, strings.Join(args, " "), reason)
	}
	return b, nil
}
func (t *trialState) ip(ns string, args ...string) error {
	if ns != "" {
		args = append([]string{"-n", ns}, args...)
	}
	_, err := t.exec("/usr/sbin/ip", args, "")
	return err
}
func (t *trialState) nft(ns string, script string) error {
	_, err := t.exec("/usr/sbin/ip", []string{"netns", "exec", ns, "/usr/sbin/nft", "-f", "-"}, script)
	return err
}
func (t *trialState) addNS(ns string, router bool) error {
	if err := t.ip("", "netns", "add", ns); err != nil {
		return err
	}
	if err := t.ip(ns, "link", "set", "lo", "up"); err != nil {
		return err
	}
	if router {
		return t.ip("", "netns", "exec", ns, "/usr/sbin/sysctl", "-q", "-w", "net.ipv4.ip_forward=1", "net.ipv4.conf.all.rp_filter=0", "net.ipv4.conf.default.rp_filter=0")
	}
	return nil
}
func (t *trialState) address(ns, dev, cidr string) error {
	if err := t.ip(ns, "addr", "add", cidr, "dev", dev); err != nil {
		return err
	}
	return t.ip(ns, "link", "set", dev, "up")
}

func (t *trialState) pair(ns, dev, other, port string, bridge bool) error {
	if err := t.ip(ns, "link", "add", dev, "type", "veth", "peer", "name", port, "netns", other); err != nil {
		return err
	}
	if bridge {
		if err := t.ip(other, "link", "set", port, "master", "br0"); err != nil {
			return err
		}
	}
	return t.ip(other, "link", "set", port, "up")
}

func (t *trialState) topology() error {
	// /run/netns is a temporary mount private to this PID 1. No ip netns
	// command is allowed before the mount has succeeded.
	if _, err := t.exec("/usr/bin/mount", []string{"-t", "tmpfs", "-o", "size=8M,mode=755,nodev,nosuid,noexec", "tmpfs", "/run"}, ""); err != nil {
		return err
	}
	if err := t.ip("", "link", "set", "lo", "up"); err != nil {
		return err
	}
	for i := 0; i <= len(t.tree.Hops); i++ {
		ns := node(i)
		if err := t.addNS(ns, true); err != nil {
			return err
		}
		if err := t.ip(ns, "link", "add", "br0", "type", "bridge", "mcast_snooping", "0"); err != nil {
			return err
		}
		if err := t.address(ns, "br0", linkIP(i, 1)+"/24"); err != nil {
			return err
		}
	}
	if err := t.pair("", "sfu0", node(0), "to-sfu", false); err != nil {
		return err
	}
	if err := t.address("", "sfu0", serverIP+"/30"); err != nil {
		return err
	}
	if err := t.address(node(0), "to-sfu", "10.235.0.1/30"); err != nil {
		return err
	}
	for _, subnet := range []string{"10.233.0.0/16", "10.234.0.0/16"} {
		if err := t.ip("", "route", "add", subnet, "via", "10.235.0.1"); err != nil {
			return err
		}
	}
	for _, h := range t.tree.Hops {
		if err := t.pair(h.Up.Namespace, "wan", h.Down.Namespace, h.Down.Interface, true); err != nil {
			return err
		}
		if err := t.address(h.Up.Namespace, "wan", linkIP(h.Parent, h.Index+2)+"/24"); err != nil {
			return err
		}
		if err := t.ip(h.Up.Namespace, "route", "add", "default", "via", linkIP(h.Parent, 1)); err != nil {
			return err
		}
	}
	for _, h := range t.tree.Hops {
		if err := t.backRoute(h.Index, linkIP(h.Index, 0)+"/24"); err != nil {
			return err
		}
	}
	for i, paths := range t.tree.Routes {
		ns, gw := endpointNS(i), gateway(i)
		if err := t.addNS(ns, false); err != nil {
			return err
		}
		if err := t.addNS(gw, true); err != nil {
			return err
		}
		if err := t.pair(ns, "eth0", gw, "lan", false); err != nil {
			return err
		}
		if err := t.address(ns, "eth0", deviceIP(i, 2)+"/30"); err != nil {
			return err
		}
		if err := t.address(gw, "lan", deviceIP(i, 1)+"/30"); err != nil {
			return err
		}
		if err := t.ip(ns, "route", "add", serverIP+"/32", "via", deviceIP(i, 1)); err != nil {
			return err
		}
		for _, n := range paths {
			if err := t.pair(gw, via(n), node(n), fmt.Sprintf("c%d", i), true); err != nil {
				return err
			}
			if err := t.ip(gw, "addr", "add", linkIP(n, 100+i)+"/24", "dev", via(n)); err != nil {
				return err
			}
			if !t.q.NAT {
				subnet := deviceIP(i, 0) + "/30"
				if err := t.ip(node(n), "route", "add", subnet, "via", linkIP(n, 100+i)); err != nil {
					return err
				}
				if err := t.backRoute(n, subnet); err != nil {
					return err
				}
			}
		}
		if err := t.activate(i, paths[0]); err != nil {
			return err
		}
	}
	return nil
}

func (t *trialState) backRoute(leaf int, prefix string) error {
	for n := leaf; n > 0; {
		parent := t.tree.Hops[n-1].Parent
		if err := t.ip(node(parent), "route", "add", prefix, "via", linkIP(parent, n+2)); err != nil {
			return err
		}
		n = parent
	}
	return nil
}

func (t *trialState) activate(i, n int) error {
	gw := gateway(i)
	if old := t.active[i]; old != 0 {
		if err := t.readMapping(i); err != nil {
			return err
		}
		// Link down retires only the MASQUERADE mappings held by this test
		// gateway. A fresh, disjoint source port range proves subsequent use.
		if err := t.ip(gw, "link", "set", via(old), "down"); err != nil {
			return err
		}
		t.epoch[i]++
	}
	low := 16000 + (t.epoch[i]%900)*48
	mapping := ""
	media := "udp dport 27882"
	if t.q.TCP {
		media = "tcp dport 27881"
	}
	if t.q.NAT {
		mapping = fmt.Sprintf("chain translate { type nat hook postrouting priority srcnat; ip saddr %s %s masquerade to :%d-%d; ip saddr %s masquerade; }", deviceIP(i, 2), media, low, low+47, deviceIP(i, 2))
	}
	script := fmt.Sprintf(`
table ip qa {
 chain filter { type filter hook forward priority filter; policy drop;
  iifname "lan" ip saddr %s ip daddr %s tcp dport 27880 accept
  iifname "lan" ip saddr %s ip daddr %s %s accept
  iifname "lan" udp dport 27882 counter drop
  iifname "lan" ip saddr %s ip daddr %s udp dport 27883 accept
  oifname "lan" ip saddr %s ip daddr %s ct state established,related accept
 }
 %s
}
`, deviceIP(i, 2), serverIP, deviceIP(i, 2), serverIP, media, deviceIP(i, 2), serverIP, serverIP, deviceIP(i, 2), mapping)
	if t.epoch[i] > 0 {
		script = "delete table ip qa\n" + script
	}
	if err := t.nft(gw, script); err != nil {
		return err
	}
	if err := t.ip(gw, "link", "set", via(n), "up"); err != nil {
		return err
	}
	if err := t.ip(gw, "route", "replace", "default", "via", linkIP(n, 1), "dev", via(n)); err != nil {
		return err
	}
	t.active[i] = n
	addr := deviceIP(i, 2)
	port := ""
	if t.q.NAT {
		addr = linkIP(n, 100+i)
		proto := "udp"
		if t.q.TCP {
			proto = "tcp"
		}
		port = fmt.Sprintf(" %s sport %d-%d", proto, low, low+47)
	}
	// Measure after NAT at the last hop before the SFU, independently of the
	// gateway's own rules. A changed rule alone cannot prove a handoff.
	table := fmt.Sprintf("audit%d", i)
	rule := fmt.Sprintf("table ip %s { chain qa_forward { type filter hook forward priority filter; oifname \"to-sfu\" ip saddr %s %s%s counter; }\n}\n", table, addr, media, port)
	if t.epoch[i] > 0 {
		rule = "delete table ip " + table + "\n" + rule
	}
	if err := t.nft(node(0), rule); err != nil {
		return err
	}
	t.result.Mappings = append(t.result.Mappings, kernel.Mapping{Peer: t.q.Scenario.Peers[i].ID, Path: t.tree.Hops[n-1].ID, Address: addr, Ports: strings.TrimSpace(port), Epoch: t.epoch[i]})
	return nil
}

func (t *trialState) counters(ns, table string) ([]int64, error) {
	b, err := t.exec("/usr/sbin/ip", []string{"netns", "exec", ns, "/usr/sbin/nft", "-j", "list", "table", "ip", table}, "")
	if err != nil {
		return nil, err
	}
	var r struct {
		NFTables []struct {
			Rule struct {
				Expr []struct{ Counter *struct{ Packets int64 } }
			}
		}
	}
	if err = json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	var values []int64
	for _, v := range r.NFTables {
		for _, ex := range v.Rule.Expr {
			if ex.Counter != nil {
				values = append(values, ex.Counter.Packets)
			}
		}
	}
	return values, nil
}
func (t *trialState) readMapping(i int) error {
	v, err := t.counters(node(0), fmt.Sprintf("audit%d", i))
	if err != nil {
		return err
	}
	if len(v) != 1 {
		return errors.New("missing mapping evidence")
	}
	for n := len(t.result.Mappings) - 1; n >= 0; n-- {
		m := &t.result.Mappings[n]
		if m.Peer == t.q.Scenario.Peers[i].ID {
			m.Packets = v[0]
			if m.Packets == 0 {
				t.result.Warnings = append(t.result.Warnings, m.Peer+": no media transport packets reached the SFU on "+m.Path)
			}
			break
		}
	}
	return nil
}
