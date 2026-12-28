package kernel

import (
	"strings"
	"testing"

	"lk-network-lab/internal/scenario"
)

func TestQueuePlan(t *testing.T) {
	h := Hop{Users: 2, Up: Direction{"wan", "lkn2"}, Down: Direction{"d2", "lkn0"}}
	p := scenario.Profile{Rate: 2000, Queue: 100, Delay: 80, Jitter: 2, Loss: 1.5, Burst: 4, Duplicate: 1, Reorder: 5}
	down := QueuePlan(h, false, p, false, 23, true)
	for _, k := range []string{"del dev d2 root", "htb default 1", "rate 2000kbit", "parent 10:1 handle 20: netem", "delay 80ms 2ms", "loss gemodel 0.38071066% 25.00000000% 100% 0%", "match ip sport 27882 0xfffe", "seed 23"} {
		if !strings.Contains(down, k) {
			t.Fatal(k, down)
		}
	}
	h.Users = 1
	up := QueuePlan(h, true, p, true, 24, false)
	if !strings.Contains(up, "tbf rate") || !strings.Contains(up, "dev wan") || !strings.Contains(up, "match ip dport 27881 0xffff") || strings.Contains(up, "htb") {
		t.Fatal(up)
	}
}
