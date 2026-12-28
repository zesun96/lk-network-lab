package physnet

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lk-network-lab/internal/scenario"
)

func sample(t *testing.T) Config {
	return Config{StateDir: t.TempDir(), Server: "192.168.3.147", UDP: 17882, TCP: 17881, Ports: []Port{{ID: "a", Interface: "test.10", Subnet: "10.61.10.0/24"}}}
}

func TestLocalRestrictions(t *testing.T) {
	cfg := sample(t)
	for _, change := range []func(*Config){
		func(c *Config) { c.Server = "8.8.8.8" },
		func(c *Config) { c.Server = "10.61.10.23" },
		func(c *Config) { c.Server = "example.invalid" },
		func(c *Config) { c.UDP = 9443 },
		func(c *Config) { c.TCP = 22 },
		func(c *Config) { c.Ports[0].Interface = "lo" },
		func(c *Config) { c.Ports[0].Interface = "ifb0" },
		func(c *Config) { c.Ports[0].Interface = "-bad" },
		func(c *Config) { c.Ports[0].Subnet = "10.61.10.1/24" },
		func(c *Config) { c.Ports = append(c.Ports, Port{"b", "test.11", "10.61.10.128/25"}) },
	} {
		next := cfg
		next.Ports = slices.Clone(cfg.Ports)
		change(&next)
		if _, err := New(next); err == nil {
			t.Errorf("accepted %+v", next)
		}
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []Target{{"unknown", ""}, {"a", "10.61.10.0"}, {"a", "10.61.10.255"}, {"a", "10.61.11.22"}, {"a", "::1"}, {"a", "all"}} {
		if _, err = e.target(tc); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}

func TestFilterAndQueueScope(t *testing.T) {
	cfg := sample(t)
	port := cfg.Ports[0]
	for _, test := range []struct {
		client string
		down   bool
		proto  string
		port   int
		match  string
	}{
		{"", false, "udp", 17882, "src_ip 10.61.10.0/24 dst_ip 192.168.3.147 dst_port 17882"},
		{"10.61.10.22", true, "tcp", 17881, "src_ip 192.168.3.147 dst_ip 10.61.10.22 src_port 17881"},
	} {
		args := filter(Target{port.ID, test.client}, port, cfg.Server, test.down, test.proto, test.port, "q0")
		if !strings.Contains(strings.Join(args, " "), "flower skip_hw ip_proto "+test.proto+" "+test.match+" action mirred egress redirect dev q0") {
			t.Fatal(args)
		}
		if test.down != (args[4] == "egress") {
			t.Fatal(args)
		}
	}
	for _, p := range []scenario.Profile{{Loss: 101}, {Queue: 200}, {Burst: 3}, {Opportunities: &scenario.Opportunities{}}} {
		if Validate(scenario.Profile{}, p) == nil {
			t.Errorf("accepted %v", p)
		}
	}
	p := scenario.Profile{Delay: 65, Jitter: 12, Loss: 3, Burst: 2, Rate: 400, Queue: 220, Duplicate: 3, Reorder: 4}
	args := strings.Join(netem("dev0", "change", p), " ")
	for _, must := range []string{"netem limit 13 delay 65ms 12ms", "loss gemodel 1.54639175% 50.00000000% 100% 0%", "duplicate 3.00000000%", "reorder 4.00000000%", "rate 400kbit"} {
		if !strings.Contains(args, must) {
			t.Fatal(args)
		}
	}
	p.Block = true
	args = strings.Join(netem("dev0", "change", p), " ")
	if strings.Contains(args, "duplicate") || !strings.Contains(args, "100.00000000%") {
		t.Fatal(args)
	}
}

type fakeLinux struct {
	log     []string
	reject  string
	reply   map[string]string
	ifbs    []string
	clsact  bool
	foreign bool
}

func (f *fakeLinux) command(ctx context.Context, tool string, args ...string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s := tool + " " + strings.Join(args, " ")
	f.log = append(f.log, s)
	if f.reject != "" && strings.Contains(s, f.reject) {
		return nil, errors.New("injected failure")
	}
	if data, ok := f.reply[s]; ok {
		return []byte(data), nil
	}
	switch {
	case s == "ip -j address show dev test.10":
		return []byte(`[{"ifindex":3,"ifname":"test.10","mtu":1500,"flags":["UP"],"addr_info":[{"family":"inet","local":"10.61.10.1","prefixlen":24}]}]`), nil
	case s == "ip -j -4 route get 192.168.3.147":
		return []byte(`[{"dev":"uplink"}]`), nil
	case s == "ip -j -4 route show table all default dev test.10":
		return []byte("[]"), nil
	case s == "tc -j qdisc show dev test.10":
		if f.clsact {
			return []byte(`[{"kind":"fq_codel"},{"kind":"clsact"}]`), nil
		}
		return []byte(`[{"kind":"fq_codel"}]`), nil
	case strings.HasPrefix(s, "ip -j -d link show"):
		devices := []link{{Name: "test.10", Index: 3}}
		for _, ifb := range f.ifbs {
			row := link{Name: ifb, Index: int(ifb[len(ifb)-1]) + 10}
			row.Info.Kind = "ifb"
			if strings.HasSuffix(s, " dev "+ifb) {
				return json.Marshal([]link{row})
			}
			devices = append(devices, row)
		}
		return json.Marshal(devices)
	case strings.HasPrefix(s, "ip link add name "):
		f.ifbs = append(f.ifbs, args[3])
	case strings.HasPrefix(s, "ip link delete dev "):
		f.ifbs = slices.DeleteFunc(f.ifbs, func(name string) bool { return name == args[3] })
	case strings.HasPrefix(s, "ip link set dev lkifb"), strings.HasPrefix(s, "tc qdisc replace dev lkifb"), strings.HasPrefix(s, "tc qdisc change dev lkifb"):
	case strings.HasPrefix(s, "tc -j -s qdisc show dev lkifb"):
		return []byte(`[{"kind":"netem","handle":"ab10:","bytes":201,"packets":222,"drops":4,"backlog":9}]`), nil
	case s == "tc qdisc add dev test.10 clsact":
		f.clsact = true
	case s == "tc qdisc del dev test.10 clsact":
		f.clsact = false
	case strings.HasPrefix(s, "tc filter add dev test.10 "), strings.HasPrefix(s, "tc filter del dev test.10 "):
	case strings.HasPrefix(s, "tc -j filter show dev test.10 "):
		if f.foreign {
			return []byte(`[{"kind":"matchall","protocol":"all","pref":5}]`), nil
		}
		return []byte("[]"), nil
	default:
		return nil, errors.New("unexpected operation: " + s)
	}
	return nil, nil
}

func gateway(t *testing.T) (*Engine, *fakeLinux) {
	e, err := New(sample(t))
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeLinux{reply: map[string]string{}}
	e.run = host.command
	return e, host
}

func TestPreflightRefusesSharedPorts(t *testing.T) {
	for cmd, output := range map[string]string{
		"tc -j qdisc show dev test.10":                      `[{"kind":"clsact"}]`,
		"ip -j -4 route get 192.168.3.147":                  `[{"dev":"test.10"}]`,
		"ip -j -4 route show table all default dev test.10": `[{"dev":"test.10"}]`,
		"ip -j address show dev test.10":                    `[{"ifname":"test.10","ifindex":3,"flags":["UP"],"addr_info":[{"family":"inet","local":"10.61.11.1","prefixlen":24}]}]`,
	} {
		e, f := gateway(t)
		f.reply[cmd] = output
		if err := e.Apply(t.Context(), Target{Port: "a"}, scenario.Profile{}, scenario.Profile{}); err == nil {
			t.Fatal("unsafe preflight", cmd)
		}
		if f.clsact || len(f.ifbs) > 0 || e.lock != nil {
			t.Fatalf("leaked state %+v", f)
		}
		for _, call := range f.log {
			if !strings.Contains(call, " -j ") {
				t.Fatal("unexpected write", call)
			}
		}
	}
}

func TestPartialFailureAndRetry(t *testing.T) {
	for _, fail := range []string{"tc qdisc replace", "tc qdisc add dev test.10", "ingress protocol", "egress protocol"} {
		e, f := gateway(t)
		f.reject = fail
		if err := e.Apply(t.Context(), Target{Port: "a"}, scenario.Profile{}, scenario.Profile{}); err == nil {
			t.Fatal("setup unexpectedly succeeded")
		}
		if f.clsact || len(f.ifbs) > 0 || e.lock != nil {
			t.Fatalf("leaked state %v", f.log)
		}
	}
	e, f := gateway(t)
	if err := e.Apply(t.Context(), Target{Port: "a"}, scenario.Profile{}, scenario.Profile{}); err != nil {
		t.Fatal(err)
	}
	f.reject = "ip link delete"
	if err := e.Clear(t.Context()); err == nil {
		t.Fatal("failed removal went unnoticed")
	}
	if _, err := os.Stat(e.path()); err != nil {
		t.Fatal("missing recovery record", err)
	}
	f.reject = ""
	if err := e.Clear(t.Context()); err != nil || len(f.ifbs) != 0 {
		t.Fatal("retry", err)
	}
}

func TestRunAndRestore(t *testing.T) {
	e, f := gateway(t)
	target := Target{"a", "10.61.10.2"}
	empty := scenario.Profile{}
	if err := e.Check(t.Context(), Target{"a", "10.61.10.1"}); err == nil {
		t.Fatal("gateway address accepted")
	}
	if err := e.Apply(t.Context(), target, empty, empty); err != nil {
		t.Fatal(err)
	}
	start := len(f.log)
	if err := e.Apply(t.Context(), target, empty, scenario.Profile{Rate: 600}); err != nil {
		t.Fatal(err)
	}
	if start+1 != len(f.log) || !strings.HasPrefix(f.log[start], "tc qdisc change dev "+e.active.device(1)) {
		t.Fatal(f.log[start:])
	}
	if err := e.Apply(t.Context(), Target{Port: "a"}, empty, empty); err == nil {
		t.Fatal("bypassed active target exclusion")
	}
	a, b, err := e.Stats(t.Context())
	if err != nil || a != b || a != (Counters{Bytes: 201, Packets: 222, Drops: 4, Backlog: 9}) {
		t.Fatalf("counters %+v %+v %v", a, b, err)
	}
	f.foreign = true
	if err := e.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.ifbs) > 0 || !f.clsact {
		t.Fatal("unrelated filter must retain clsact")
	}
	if err := e.Clear(t.Context()); err != nil {
		t.Fatal("clear not idempotent", err)
	}
}

func TestStaleLeaseAndConcurrentFilter(t *testing.T) {
	e, f := gateway(t)
	empty := scenario.Profile{}
	if err := e.Apply(t.Context(), Target{Port: "a"}, empty, empty); err != nil {
		t.Fatal(err)
	}
	up := e.active.device(0)
	e.release()
	// Recovery must still work when the enrollment file is missing.
	e = &Engine{dir: e.dir, run: f.command}
	f.reply["ip -j -d link show"] = `[{"ifindex":3,"ifname":"test.10"},{"ifindex":77,"ifname":"` + up + `","linkinfo":{"info_kind":"ifb"}}]`
	if err := e.Clear(t.Context()); err == nil || !f.clsact || len(f.ifbs) != 2 {
		t.Fatal("modified a replaced device")
	}
	delete(f.reply, "ip -j -d link show")
	f.reply["tc -j filter show dev test.10 ingress"] = `[
		{"kind":"flower","pref":41410,"protocol":"ip"},
		{"kind":"flower","pref":41410,"protocol":"ip","options":{"handle":1,"actions":[{"kind":"mirred","to_dev":"` + up + `"}]}},
		{"kind":"u32","pref":1,"protocol":"ip","options":{"handle":"800::1"}}]`
	if err := e.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !f.clsact || len(f.ifbs) != 0 || !slices.Contains(f.log, "tc filter del dev test.10 ingress protocol ip pref 41410 handle 1 flower") {
		t.Fatal("failed to preserve an unrelated filter while recovering lease")
	}
}

func TestRecoverWithoutConfig(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if err := Recover(ctx, ""); err == nil {
		t.Fatal("an empty path must not select the working directory")
	}
	if err := Recover(ctx, filepath.Join(dir, "absent")); err != nil {
		t.Fatal(err)
	}
	if err := Recover(ctx, dir); err != nil {
		t.Fatal(err)
	}
	f := &fakeLinux{}
	e := &Engine{dir: dir, run: f.command}
	l := lease{Target: Target{"a", "10.61.10.2"}, ID: "01234567", Interface: "test.10", Index: 3, IFBIndex: [2]int{20, 21}, Attached: true}
	if err := e.save(&l); err != nil {
		t.Fatal(err)
	}
	if got, err := e.loadLease(); err != nil || *got != l {
		t.Fatalf("unexpected journal: %+v, %v", got, err)
	}
	raw, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	original := string(raw)
	for before, after := range map[string]string{
		"test.10": "lo", "01234567": "../badid", "10.61.10.2": "8.8.8.8",
		`"a"`: `"../a"`, `"Index":3`: `"Index":1`, `"Attached":true`: `"Attached":false`,
		"[20,21]": "[20,20]", "21]": "3]", "20,": "20,21,",
		"{": `{"ID":"duplicate",`, `"Target"`: `"Unknown":1,"Target"`,
	} {
		corrupt := strings.Replace(original, before, after, 1)
		if err := os.WriteFile(e.path(), []byte(corrupt), 0600); err != nil {
			t.Fatal(err)
		}
		if err := e.Clear(ctx); err == nil || len(f.log) != 0 {
			t.Fatalf("accepted invalid journal %s", corrupt)
		}
		if _, err := os.Stat(e.path()); err != nil {
			t.Fatal("rejected journal should be retained", err)
		}
	}
	if err := Recover(ctx, dir); err == nil {
		t.Fatal("corrupt journal accepted")
	}
}

func TestRuntimeFaults(t *testing.T) {
	e, f := gateway(t)
	empty := scenario.Profile{}
	target := Target{Port: "a"}
	if err := e.Validate(empty, empty); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply(t.Context(), target, empty, empty); err != nil {
		t.Fatal(err)
	}
	f.reply["tc -j -s qdisc show dev "+e.active.device(1)] = `[{"kind":"pfifo","handle":"ab10:"}]`
	if _, _, err := e.Stats(t.Context()); err == nil {
		t.Fatal("mismatched queue accepted")
	}
	f.reject = "tc qdisc change"
	if err := e.Apply(t.Context(), target, scenario.Profile{Block: true}, empty); err == nil {
		t.Fatal("failed change reported as success")
	}
	if e.active != nil || f.clsact || len(f.ifbs) != 0 {
		t.Fatal("failed profile change did not roll back")
	}
	if err := os.WriteFile(e.path(), []byte(`{"ID":"../../","Interface":"lo","Index":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	count := len(f.log)
	if err := e.Clear(t.Context()); err == nil || len(f.log) != count {
		t.Fatal("corrupt journal accepted")
	}
}

func TestClearStageKeepsCountersAndDisablesPreviousCondition(t *testing.T) {
	e, f := gateway(t)
	target := Target{Port: "a"}
	impaired := scenario.Profile{Rate: 32, Delay: 75, Jitter: 10, Reorder: 30, Duplicate: 4, Loss: 3, Burst: 3}
	clean := scenario.Profile{}
	if err := e.Apply(t.Context(), target, impaired, clean); err != nil {
		t.Fatal(err)
	}
	next := len(f.log)
	if err := e.Apply(t.Context(), target, clean, clean); err != nil {
		t.Fatal(err)
	}
	want := "tc qdisc change dev " + e.active.device(0) + " root handle ab10: netem limit 4096 loss random 0.00000000% 0.00000000% rate 0kbit"
	if !slices.Equal(f.log[next:], []string{want}) {
		t.Fatalf("unexpected reset: %v", f.log[next:])
	}
	if err := e.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
}
