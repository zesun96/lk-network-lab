package network

import (
	"sort"
	"time"

	"lk-network-lab/internal/scenario"
)

// Reserve bytes in a transmission calendar. Idle credit expires at the end of
// a slot, and an overflow does not consume the next packet's service budget.
func (l *lane) reserve(now time.Time, size int) (time.Time, bool) {
	o := l.profile.Opportunities
	const unit = int64(scenario.OpportunityBytes)
	n := int64(len(o.Times))
	elapsed := max(0, int64((now.Sub(l.origin)+ms-1)/ms))
	period := int64(o.Period)
	var epoch int64
	// A slot at period belongs to the preceding cycle. This also handles
	// traces with a slot at zero and a second at the cycle boundary.
	if period > 0 && elapsed > 0 {
		epoch = (elapsed - 1) / period
	}
	i := sort.Search(len(o.Times), func(i int) bool { return int64(o.Times[i]) >= elapsed-epoch*period })
	start := max((epoch*n+int64(i))*unit, l.used)
	end := start + int64(max(size, 1))
	slot := (end - 1) / unit
	if period == 0 && slot >= n {
		l.count.Exhausted++
		return now, false
	}
	at := l.origin.Add(time.Duration((slot/n)*period+int64(o.Times[slot%n])) * ms)
	queue := l.profile.Queue
	if queue == 0 {
		queue = 250
	}
	if at.Sub(now) > time.Duration(queue)*ms {
		l.count.Overflow++
		return now, false
	}
	l.used = end
	l.count.Scheduled += int64(size)
	return at, true
}
