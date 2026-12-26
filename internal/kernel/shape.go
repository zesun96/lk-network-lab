package kernel

import (
	"fmt"
	"strings"

	"lk-network-lab/internal/scenario"
)

// QueuePlan builds a tc batch using generated names. Signaling bypasses the
// media class. The additional UDP port belongs to the optional calibration flow.
func QueuePlan(h Hop, up bool, p scenario.Profile, tcp bool, seed int64, replace bool) string {
	dir := h.Down
	port := "sport"
	if up {
		dir = h.Up
		port = "dport"
	}
	dev := dir.Interface
	var b strings.Builder
	if replace {
		fmt.Fprintf(&b, "qdisc del dev %s root\n", dev)
	}
	fmt.Fprintf(&b, "qdisc add dev %s root handle 1: prio bands 3 priomap 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1\n", dev)
	proto, match := 17, "27882 0xfffe"
	if tcp {
		proto, match = 6, "27881 0xffff"
	}
	fmt.Fprintf(&b, "filter add dev %s parent 1: protocol ip prio 1 u32 match ip protocol %d 0xff match ip %s %s flowid 1:1\n", dev, proto, port, match)
	parent := "1:1"
	limit := 4096
	if p.Rate > 0 {
		duration := p.Queue
		if duration == 0 {
			duration = 250
		}
		// Allow at least two MTUs and one 10ms scheduling quantum.
		burst := max(3100, (p.Rate*10+7)/8)
		limit = max(2, min(65535, (p.Rate*(duration+p.Delay+2*p.Jitter)+9599)/9600))
		if h.Users > 1 {
			fmt.Fprintf(&b, "qdisc replace dev %s parent 1:1 handle 10: htb default 1\n", dev)
			fmt.Fprintf(&b, "class add dev %s parent 10: classid 10:1 htb rate %dkbit ceil %dkbit burst %d cburst %d quantum 1514\n", dev, p.Rate, p.Rate, burst, burst)
		} else {
			fmt.Fprintf(&b, "qdisc replace dev %s parent 1:1 handle 10: tbf rate %dkbit burst %d latency %dms\n", dev, p.Rate, burst, duration)
		}
		parent = "10:1"
	}
	fmt.Fprintf(&b, "qdisc replace dev %s parent %s handle 20: netem limit %d", dev, parent, limit)
	if p.Delay > 0 || p.Jitter > 0 || p.Reorder > 0 {
		delay := max(1, p.Delay)
		if p.Delay == 0 && p.Reorder > 0 {
			delay = 30
		}
		fmt.Fprintf(&b, " delay %dms", delay)
		if p.Jitter > 0 {
			fmt.Fprintf(&b, " %dms", p.Jitter)
		}
	}
	if p.Loss > 0 {
		fmt.Fprintf(&b, " loss random %.8f%%", p.Loss)
		if p.Burst > 1 {
			fmt.Fprintf(&b, " %.4f%%", 100-100/float64(p.Burst))
		}
	}
	if p.Duplicate > 0 {
		fmt.Fprintf(&b, " duplicate %.8f%%", p.Duplicate)
	}
	if p.Reorder > 0 {
		fmt.Fprintf(&b, " reorder %.8f%%", p.Reorder)
	}
	if p.Loss != 0 || p.Duplicate != 0 || p.Jitter != 0 || p.Reorder != 0 {
		fmt.Fprintf(&b, " seed %d", uint32(seed))
	}
	b.WriteByte('\n')
	return b.String()
}
