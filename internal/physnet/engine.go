package physnet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"lk-network-lab/internal/scenario"
)

// Engine owns at most one pair of IFBs. The test port retains its root queue;
// only matching IPv4 traffic enters the separate ingress and egress devices.
type Engine struct {
	bridge      *LinuxBridge
	moving      *accessRecord
	mu          sync.Mutex
	ports       map[string]Port
	server, dir string
	udp, tcp    int
	run         runner
	active      *lease
	lock        *os.File
	last        [2]scenario.Profile
}

type lease struct {
	Target    Target
	Interface string
	Index     int
	ID        string
	IFBIndex  [2]int
	Attached  bool
}

func (l *lease) device(d int) string { return fmt.Sprintf("lkifb%s%d", l.ID, d) }

type link struct {
	Name      string   `json:"ifname"`
	Index     int      `json:"ifindex"`
	MTU       int      `json:"mtu"`
	Flags     []string `json:"flags"`
	Addresses []struct {
		Local  string `json:"local"`
		Family string `json:"family"`
		Bits   int    `json:"prefixlen"`
	} `json:"addr_info"`
	Info struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
}

type qdisc struct {
	Kind   string
	Handle string
	Counters
}

func (e *Engine) read(ctx context.Context, value any, tool string, args ...string) error {
	data, err := e.run(ctx, tool, append([]string{"-j"}, args...)...)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, value) != nil {
		return fmt.Errorf("invalid JSON output from %s", tool)
	}
	return nil
}

func (e *Engine) check(ctx context.Context, t Target) (link, error) {
	var out link
	p, err := e.target(t)
	if err != nil {
		return out, err
	}
	if e.active != nil {
		return out, errors.New("a physical test is already active")
	}
	var devs []link
	if err := e.read(ctx, &devs, "ip", "address", "show", "dev", p.Interface); err != nil {
		return out, err
	}
	if len(devs) != 1 || devs[0].Name != p.Interface || devs[0].Index <= 1 || !slices.Contains(devs[0].Flags, "UP") || slices.Contains(devs[0].Flags, "LOOPBACK") {
		return out, errors.New("test interface is missing, down or loopback")
	}
	out = devs[0]
	prefix := netip.MustParsePrefix(p.Subnet)
	matched := false
	for _, a := range out.Addresses {
		if a.Family != "inet" {
			continue
		}
		ip, err := netip.ParseAddr(a.Local)
		if err != nil || a.Bits != prefix.Bits() || !prefix.Contains(ip) || a.Local == t.Client {
			return out, errors.New("test port must serve only the configured IPv4 subnet and cannot target the gateway")
		}
		matched = true
	}
	if !matched {
		return out, errors.New("missing configured IPv4 subnet on the test port")
	}
	var route []struct{ Dev string }
	if err = e.read(ctx, &route, "ip", "-4", "route", "get", e.server); err != nil {
		return out, err
	}
	if len(route) != 1 || route[0].Dev == "" || route[0].Dev == p.Interface {
		return out, errors.New("test port cannot be the QA uplink")
	}
	var defaults []json.RawMessage
	if err = e.read(ctx, &defaults, "ip", "-4", "route", "show", "table", "all", "default", "dev", p.Interface); err != nil {
		return out, err
	}
	if len(defaults) > 0 {
		return out, errors.New("test port cannot carry a default route")
	}
	var roots []qdisc
	if err = e.read(ctx, &roots, "tc", "qdisc", "show", "dev", p.Interface); err != nil {
		return out, err
	}
	for _, q := range roots {
		if q.Kind == "ingress" || q.Kind == "clsact" {
			return out, errors.New("test interface already has ingress or clsact policies")
		}
	}
	return out, nil
}

// Check is read-only. Apply repeats preflight under the process lock.
func (e *Engine) Check(ctx context.Context, t Target) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, err := e.check(ctx, t)
	return err
}

// Apply starts a run or updates the current run on the same target. The
// caller schedules stage changes and invokes Clear when the lease expires.
func (e *Engine) Apply(ctx context.Context, t Target, up, down scenario.Profile) (err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err = Validate(up, down); err != nil {
		return err
	}
	profiles := [2]scenario.Profile{up, down}
	if e.lock != nil && e.active == nil {
		return errors.New("a switch test is active")
	}
	if e.active != nil && t != e.active.Target {
		return errors.New("another target is active")
	}
	defer func() {
		if err == nil || e.lock == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = errors.Join(err, e.clear(cleanup))
	}()
	if e.active == nil {
		if err = e.acquire(); err != nil {
			return err
		}
		if !e.journalsClear() {
			return errors.New("recover the saved gateway lease before starting another run")
		}
		var device link
		if device, err = e.check(ctx, t); err != nil {
			return err
		}
		if err = e.start(ctx, t, device, profiles); err != nil {
			return err
		}
	} else {
		for d, p := range profiles {
			if p == e.last[d] {
				continue
			}
			if _, err = e.run(ctx, "tc", netem(e.active.device(d), "change", p)...); err != nil {
				return err
			}
		}
		err = ctx.Err()
	}
	e.last = profiles
	return err
}

func (e *Engine) start(ctx context.Context, t Target, test link, profiles [2]scenario.Profile) error {
	id := make([]byte, 4)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	l := &lease{Target: t, Interface: test.Name, Index: test.Index, ID: fmt.Sprintf("%x", id)}
	// Check the generated names before journaling. Do not rely on ifalias:
	// some drivers/kernels silently ignore the alias at link creation.
	var devices []link
	if err := e.read(ctx, &devices, "ip", "-d", "link", "show"); err != nil {
		return err
	}
	for _, v := range devices {
		if v.Name == l.device(0) || v.Name == l.device(1) {
			return errors.New("temporary IFB name already in use")
		}
	}
	if err := e.save(l); err != nil {
		return err
	}
	e.active = l
	for d, p := range profiles {
		dev := l.device(d)
		if _, err := e.run(ctx, "ip", "link", "add", "name", dev, "numtxqueues", "1", "mtu", fmt.Sprint(test.MTU), "type", "ifb"); err != nil {
			return err
		}
		var obj []link
		if err := e.read(ctx, &obj, "ip", "-d", "link", "show", "dev", dev); err != nil {
			return err
		}
		if len(obj) != 1 || obj[0].Name != dev || obj[0].Info.Kind != "ifb" || obj[0].Index <= 1 {
			return errors.New("cannot verify temporary IFB identity")
		}
		l.IFBIndex[d] = obj[0].Index
		if _, err := e.run(ctx, "tc", netem(dev, "replace", p)...); err != nil {
			return err
		}
		if _, err := e.run(ctx, "ip", "link", "set", "dev", dev, "up"); err != nil {
			return err
		}
	}
	if _, err := e.run(ctx, "tc", "qdisc", "add", "dev", test.Name, "clsact"); err != nil {
		return err
	}
	l.Attached = true
	if err := e.save(l); err != nil {
		return err
	}
	for d := 0; d < 2; d++ {
		for _, entry := range []struct {
			proto string
			port  int
		}{{"udp", e.udp}, {"tcp", e.tcp}} {
			if _, err := e.run(ctx, "tc", filter(t, e.ports[t.Port], e.server, d == 1, entry.proto, entry.port, l.device(d))...); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (e *Engine) Stats(ctx context.Context) (up, down Counters, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil {
		return
	}
	for d, c := range []*Counters{&up, &down} {
		var q []qdisc
		if err = e.read(ctx, &q, "tc", "-s", "qdisc", "show", "dev", e.active.device(d)); err != nil {
			return
		}
		if len(q) != 1 || q[0].Kind != "netem" || q[0].Handle != "ab10:" {
			err = errors.New("gateway media queue no longer exists")
			return
		}
		*c = q[0].Counters
	}
	return
}

func (e *Engine) path() string { return filepath.Join(e.dir, "physnet-v1.json") }
