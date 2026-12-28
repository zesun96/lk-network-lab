package physnet

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lk-network-lab/internal/scenario"
)

type runner func(context.Context, string, ...string) ([]byte, error)

func command(ctx context.Context, tool string, args ...string) ([]byte, error) {
	if runtime.GOOS != "linux" || tool != "ip" && tool != "tc" && tool != "bridge" {
		return nil, errors.New("physical controls require Linux iproute2")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/usr/sbin/"+tool, args...)
	c.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := c.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("%s: %.256s", tool, strings.TrimSpace(string(exit.Stderr)))
		}
	}
	return out, err
}

func filter(t Target, p Port, server string, down bool, proto string, port int, ifb string) []string {
	src, dst := p.Subnet, server
	if t.Client != "" {
		src = t.Client
	}
	hook, field := "ingress", "dst_port"
	if down {
		src, dst = dst, src
		hook, field = "egress", "src_port"
	}
	pref := "41410"
	if proto == "tcp" {
		pref = "41411"
	}
	return []string{"filter", "add", "dev", p.Interface, hook, "protocol", "ip", "pref", pref, "handle", "1", "flower", "skip_hw", "ip_proto", proto, "src_ip", src, "dst_ip", dst, field, strconv.Itoa(port), "action", "mirred", "egress", "redirect", "dev", ifb}
}

// Keep one qdisc throughout the timeline. Each tc invocation builds a fresh
// tc_netem_qopt, so omitting delay, jitter, duplicate and reorder sets these
// fields (including the reorder gap) to zero. The kernel only updates the
// optional rate and correlation attributes when present. Pass both even
// when clearing a condition. Packets already queued retain their send time.
func netem(dev, op string, p scenario.Profile) []string {
	limit := 4096
	if p.Rate > 0 {
		queue := p.Queue
		if queue == 0 {
			queue = 250
		}
		// Approximate a time budget in 1200-byte media packets.
		limit = int(max(2, min(65535, (int64(p.Rate)*int64(queue+p.Delay+2*p.Jitter)+9599)/9600)))
	}
	args := []string{"qdisc", op, "dev", dev, "root", "handle", "ab10:", "netem", "limit", strconv.Itoa(limit)}
	if p.Delay > 0 || p.Jitter > 0 || p.Reorder > 0 {
		delay := max(1, p.Delay)
		if p.Delay == 0 && p.Reorder > 0 {
			delay = 30
		}
		args = append(args, "delay", strconv.Itoa(delay)+"ms")
		if p.Jitter > 0 {
			args = append(args, strconv.Itoa(p.Jitter)+"ms")
		}
	}
	correlation := 0.0
	if p.Burst > 1 {
		correlation = 100 - 100/float64(p.Burst)
	}
	if p.Block {
		p.Loss = 100
		correlation = 0
		p.Duplicate = 0
	}
	percent := func(v float64) string { return strconv.FormatFloat(v, 'f', 8, 64) + "%" }
	args = append(args, "loss", "random", percent(p.Loss), percent(correlation))
	if p.Duplicate > 0 {
		args = append(args, "duplicate", percent(p.Duplicate))
	}
	if p.Reorder > 0 {
		args = append(args, "reorder", percent(p.Reorder))
	}
	return append(args, "rate", strconv.Itoa(p.Rate)+"kbit")
}
