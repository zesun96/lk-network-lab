//go:build linux

package physnet

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lk-network-lab/internal/scenario"
)

func TestRecoverRefusesUntrustedState(t *testing.T) {
	e, f := gateway(t)
	l := &lease{Target: Target{Port: "a"}, ID: "01234567", Interface: "test.10", Index: 3}
	if err := e.save(l); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{e.dir, e.path()} {
		if err := os.Chmod(path, 0770); err != nil {
			t.Fatal(err)
		}
		if err := e.Clear(t.Context()); err == nil || len(f.log) > 0 {
			t.Fatalf("trusted group-writable state: %s", path)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(e.dir, "other")
	if err := os.Rename(e.path(), other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, e.path()); err != nil {
		t.Fatal(err)
	}
	if err := e.Clear(t.Context()); err == nil || len(f.log) > 0 {
		t.Fatal("followed a journal symlink")
	}
}

// Build with go test -c ./internal/physnet. In an isolated Linux environment
// run LK_PHYSNET_TEST=1 unshare --net -- ./physnet.test -test.run '^TestIsolatedGateway$' -test.v.
// This fixture creates a veth pair spanning two empty, disposable namespaces.
func isolated(t *testing.T) {
	t.Helper()
	if os.Getenv("LK_PHYSNET_TEST") != "1" {
		t.Skip("opt-in Linux namespace test")
	}
	self, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	initNS, err := os.Stat("/proc/1/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	ifaces, err := net.Interfaces()
	if err != nil || os.SameFile(self, initNS) || len(ifaces) != 1 || ifaces[0].Name != "lo" {
		t.Fatal("refusing network setup outside an empty private namespace")
	}
}

func netCmd(t *testing.T, args string) {
	t.Helper()
	fields := strings.Fields(args)
	if _, err := command(t.Context(), fields[0], fields[1:]...); err != nil {
		t.Fatalf("%s: %v", args, err)
	}
}

func TestIsolatedClient(t *testing.T) {
	if os.Getenv("LK_PHYSNET_CHILD") != "1" {
		t.Skip("internal test peer")
	}
	isolated(t)
	input := bufio.NewScanner(os.Stdin)
	fmt.Println("ready")
	if !input.Scan() || input.Text() != "setup" {
		t.Fatal("missing fixture setup")
	}
	netCmd(t, "ip link set dev lc0 up")
	netCmd(t, "ip addr add 10.115.0.2/24 dev lc0")
	netCmd(t, "ip addr add 10.115.0.3/24 dev lc0")
	netCmd(t, "ip route add 192.168.3.147/32 via 10.115.0.1")
	netCmd(t, "ip route add 192.168.3.148/32 via 10.115.0.1")
	fmt.Println("configured")
	for input.Scan() {
		var ip, server, protocol string
		var port int
		if _, err := fmt.Sscan(input.Text(), &ip, &port, &server, &protocol); err != nil {
			t.Fatal(err)
		}
		if protocol == "tcp" {
			d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}, Timeout: 400 * time.Millisecond}
			c, err := d.Dial("tcp4", net.JoinHostPort(server, strconv.Itoa(port)))
			if err == nil {
				c.Close()
			}
			fmt.Println(err == nil)
			continue
		}
		conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip)}, &net.UDPAddr{IP: net.ParseIP(server), Port: port})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Write([]byte(strings.Repeat("test", 250))); err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
		var b [8]byte
		n, _ := conn.Read(b[:])
		conn.Close()
		fmt.Println(n == 2 && string(b[:n]) == "ok")
	}
}

func TestIsolatedGateway(t *testing.T) {
	isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	binary, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, "unshare", "--net", "--", binary, "-test.run", "^TestIsolatedClient$")
	child.Env = append(os.Environ(), "LK_PHYSNET_CHILD=1")
	child.Stderr = os.Stderr
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cancel(); child.Wait() }()
	from := bufio.NewScanner(out)
	expect := func(want string) {
		t.Helper()
		if !from.Scan() || from.Text() != want {
			t.Fatalf("client response %q, expected %q", from.Text(), want)
		}
	}
	expect("ready")
	netCmd(t, "ip link set dev lo up")
	netCmd(t, "ip addr add 192.168.3.147/32 dev lo")
	netCmd(t, "ip addr add 192.168.3.148/32 dev lo")
	netCmd(t, "ip link add lg0 type veth peer name lc0")
	netCmd(t, "ip link set dev lc0 netns "+strconv.Itoa(child.Process.Pid))
	netCmd(t, "ip addr add 10.115.0.1/24 dev lg0")
	netCmd(t, "ip link set dev lg0 up")
	fmt.Fprintln(in, "setup")
	expect("configured")
	cfg := Config{StateDir: t.TempDir(), Server: "192.168.3.147", UDP: 17882, TCP: 17881, Ports: []Port{{ID: "lan", Interface: "lg0", Subnet: "10.115.0.0/24"}}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := e.Clear(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	target := Target{"lan", "10.115.0.2"}
	udp := func(server, client string, port int, up, down bool) time.Duration {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(server), Port: port})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(550 * time.Millisecond))
		start := time.Now()
		fmt.Fprintln(in, client, port, server, "udp")
		var buf [1100]byte
		n, a, err := c.ReadFromUDP(buf[:])
		if (err == nil) != up || up && (a.IP.String() != client || string(buf[:n]) != strings.Repeat("test", 250)) {
			t.Fatalf("client %s port %d upstream=%v want %v (%v)", client, port, err == nil, up, err)
		}
		if err == nil {
			if _, err = c.WriteToUDP([]byte("ok"), a); err != nil {
				t.Fatal(err)
			}
		}
		expect(strconv.FormatBool(down))
		return time.Since(start)
	}
	probe := func(client string, port int, up, down bool) time.Duration {
		t.Helper()
		return udp(cfg.Server, client, port, up, down)
	}
	tcp := func(client string, port int, ok bool) {
		t.Helper()
		c, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(cfg.Server), Port: port})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintln(in, client, port, cfg.Server, "tcp")
		expect(strconv.FormatBool(ok))
	}
	probe(target.Client, cfg.UDP, true, true)
	if err = e.Check(ctx, target); err != nil {
		t.Fatal(err)
	}
	set := func(up, down scenario.Profile) {
		t.Helper()
		if err := e.Apply(ctx, target, up, down); err != nil {
			t.Fatal(err)
		}
	}
	empty, blocked := scenario.Profile{}, scenario.Profile{Block: true}
	set(empty, empty)
	probe(target.Client, cfg.UDP, true, true)
	tcp(target.Client, cfg.TCP, true)
	set(blocked, empty)
	probe(target.Client, cfg.UDP, false, false)
	udp("192.168.3.148", target.Client, cfg.UDP, true, true)
	probe(target.Client, cfg.TCP, true, true)
	tcp(target.Client, cfg.TCP, false)
	tcp(target.Client, cfg.UDP, true)
	tcp("10.115.0.3", cfg.TCP, true)
	probe("10.115.0.3", cfg.UDP, true, true)
	probe(target.Client, 9443, true, true)
	set(empty, blocked)
	probe(target.Client, cfg.UDP, true, false)
	udp("192.168.3.148", target.Client, cfg.UDP, true, true)
	probe(target.Client, cfg.TCP, true, true)
	tcp(target.Client, cfg.TCP, false)
	tcp(target.Client, 9443, true)
	probe("10.115.0.3", cfg.UDP, true, true)
	probe(target.Client, 9443, true, true)
	set(scenario.Profile{Delay: 55, Rate: 1000, Queue: 80}, scenario.Profile{Delay: 55})
	elapsed := probe(target.Client, cfg.UDP, true, true)
	if elapsed < 90*time.Millisecond {
		t.Fatalf("delay did not apply: %s", elapsed)
	}
	up, down, err := e.Stats(ctx)
	if err != nil || up.Drops < 1 || down.Drops < 1 || up.Packets < 2 || down.Packets < 2 || up.Bytes == 0 || down.Bytes == 0 {
		t.Fatalf("unexpected counters: up=%+v down=%+v err=%v", up, down, err)
	}
	t.Logf("delay=%s up=%+v down=%+v", elapsed, up, down)
	set(scenario.Profile{Rate: 32}, empty)
	limited := probe(target.Client, cfg.UDP, true, true)
	set(empty, empty)
	cleared := probe(target.Client, cfg.UDP, true, true)
	if limited < 200*time.Millisecond || cleared >= limited/2 {
		t.Fatalf("rate limit or reset failed: %v vs %v", limited, cleared)
	}
	t.Logf("32 kbit/s=%v cleared=%v", limited, cleared)
	set(blocked, blocked)
	recovered, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = Recover(ctx, cfg.StateDir); err == nil {
		t.Fatal("a concurrent engine took another active lease")
	}
	e.release() // Simulate process exit without any cleanup.
	e.active = nil
	if err = Recover(ctx, cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	if err = recovered.Check(ctx, target); err != nil {
		t.Fatal(err)
	}
	probe(target.Client, cfg.UDP, true, true)
	netCmd(t, "tc qdisc add dev lg0 root handle 53: netem delay 1ms")
	set(empty, empty)
	netCmd(t, "tc filter add dev lg0 ingress protocol ip pref 72 handle 7 flower skip_hw ip_proto udp dst_port 9443 action pass")
	if err = e.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	// The unrelated rule is added while the lease is active. Our own
	// redirects must be removed while leaving that rule and the root intact.
	foreign := func() {
		t.Helper()
		out, err := command(ctx, "tc", "filter", "show", "dev", "lg0", "ingress")
		if err != nil || !strings.Contains(string(out), "pref 72") || strings.Contains(string(out), "4141") {
			t.Fatalf("foreign filters: %s: %v", out, err)
		}
		out, err = command(ctx, "tc", "qdisc", "show", "dev", "lg0")
		if err != nil || !strings.Contains(string(out), "netem 53:") {
			t.Fatalf("foreign qdisc: %s: %v", out, err)
		}
	}
	foreign()
	if err = e.Apply(ctx, target, empty, blocked); err == nil {
		t.Fatal("preexisting clsact accepted")
	}
	if err = e.Check(ctx, target); err == nil {
		t.Fatal("preexisting clsact was deleted")
	}
	foreign()
	probe(target.Client, cfg.UDP, true, true)
}
