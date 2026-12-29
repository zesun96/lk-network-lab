// Package replay fits a bounded network hypothesis to measured endpoint data.
// No raw log lines, account IDs, hostnames or room identifiers enter a plan.
package replay

import (
	"errors"
	"math"
	"slices"
	"sort"

	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

type Point struct {
	result.Row
	Detail struct {
		Target      float64 `json:"targetKbps"`
		Buffer      float64 `json:"bufferMs"`
		Decoded     int64   `json:"decoded"`
		Concealed   int64   `json:"concealed"`
		Available   float64 `json:"availableKbps"`
		Freeze      float64 `json:"freezeMs"`
		Clock       int64   `json:"clockMs"`
		Uncertainty int64   `json:"uncertaintyMs"`
	} `json:"detail"`
}
type Trace struct {
	Format   string  `json:"format"`
	Duration int     `json:"durationMs"`
	Partial  bool    `json:"partial"`
	Rows     []Point `json:"rows"`
}
type Options struct {
	AlignClocks           bool `json:"alignClocks"`
	Handoffs              bool `json:"handoffs"`
	Step                  int  `json:"stepMs"`
	EstimateInterruptions bool `json:"estimateInterruptions"`
	EstimateRate          bool `json:"estimateRate"`
}

type bin struct {
	priority               int
	packets, lost          float64
	rtt, jitter, available float64
}

func (b *bin) update(p Point, weight float64) {
	priority := 1
	if p.Origin == "client" {
		priority = 2
	}
	if p.Kind == "networkTrace" {
		priority = 3
	}
	if priority < b.priority {
		return
	}
	if priority > b.priority {
		*b = bin{priority: priority}
	}
	// Outbound packets are sent counts. For inbound statistics the
	// receiver reports successful packets, excluding lost ones.
	packets := p.Packets
	if p.Dir == "up" && p.Origin == "client" || p.Dir == "down" && p.Origin == "sfu" {
		packets = max(0, packets-p.Lost)
	}
	b.packets += float64(packets) * weight
	b.lost += float64(p.Lost) * weight
	b.rtt = max(b.rtt, p.RTT)
	b.jitter = max(b.jitter, p.Jitter)
	b.available = max(b.available, p.Detail.Available)
}
func (b bin) profile(opts Options) scenario.Profile {
	p := scenario.Profile{Jitter: int(math.Round(min(1000, b.jitter)))}
	if b.lost+b.packets > 0 {
		p.Loss = math.Round(b.lost*10000/(b.lost+b.packets)) / 100
	}
	if opts.EstimateRate && b.available > 0 {
		p.Rate = int(max(16, min(1000000, math.Round(b.available))))
	}
	return p
}

type interruption struct {
	from, to   int
	signalOnly bool
}

// Finer bins preserve burst shape when the optional recorder was active.
// Coarse samples cannot be used to invent sub-second measurements.
func resolution(t Trace, step int) (int, error) {
	if step != 0 {
		switch step {
		case 250, 500, 1000, 2000, 5000:
			return step, nil
		}
		return 0, errors.New("step must be 250, 500, 1000, 2000 or 5000 ms")
	}
	var d []int64
	for _, p := range t.Rows {
		if p.Kind == "networkTrace" && p.Duration > 0 {
			d = append(d, p.Duration)
		}
	}
	if len(d) > 1 {
		slices.Sort(d)
		median := d[len(d)/2]
		if median <= 375 && t.Duration <= 120000 {
			return 250, nil
		}
		if median <= 750 {
			return 500, nil
		}
	}
	return 1000, nil
}

func Derive(trace Trace, opts Options) (scenario.Plan, error) {
	var none scenario.Plan
	if trace.Format != "lk-trace-v1" || trace.Duration <= 0 || trace.Duration > scenario.MaxDuration || len(trace.Rows) == 0 || len(trace.Rows) > 12000 {
		return none, errors.New("need an lk-trace-v1 capture up to 300 seconds and 12000 records")
	}
	if trace.Partial {
		return none, errors.New("incomplete capture: export a shorter window")
	}
	rows := slices.Clone(trace.Rows)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At < rows[j].At })
	ref := &scenario.Reference{}
	if opts.AlignClocks {
		correction, err := alignClient(rows, int64(trace.Duration))
		if err != nil {
			return none, err
		}
		ref.Alignment = []scenario.ClockAlignment{correction}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].At < rows[j].At })
	}
	// Retain lead-in and a recovery tail without exceeding the runner limit.
	lead := min(2500, scenario.MaxDuration-trace.Duration)
	plan := scenario.Base("Observed network", min(scenario.MaxDuration, max(12000, lead+trace.Duration+7000)))
	plan.Reference = ref
	ref.Lead, ref.Duration = lead, trace.Duration
	mark := func(at int, kind string) {
		if len(ref.Marks) < 512 && scenario.ValidMark(kind) {
			ref.Marks = append(ref.Marks, scenario.Mark{At: lead + at, Event: kind})
		}
	}
	step, err := resolution(trace, opts.Step)
	if err != nil {
		return none, err
	}
	ref.Step = step
	bins := make([][2]bin, (trace.Duration+step-1)/step)
	var firstNet, lastNet string
	var switches []scenario.Change
	var outages, guesses []interruption
	offline, reconnect := -1, -1
	signalOnly, hasUp := true, false
	for _, p := range rows {
		if p.At < 0 || p.At > int64(trace.Duration) || p.Duration < 0 || p.Duration > 86400000 || p.Packets < 0 || p.Lost < 0 || p.Bytes < 0 || p.Nacks < 0 || p.PLI < 0 || p.RTX < 0 || p.Detail.Available < 0 || p.Detail.Uncertainty < 0 || p.Jitter < 0 || p.RTT < 0 || p.Detail.Freeze < 0 || p.Detail.Freeze > 86400000 {
			return none, errors.New("invalid trace timing or counters")
		}
		at := int(p.At)
		if p.Kind == "network" || p.Kind == "appState" || p.Kind == "quality" || p.Kind == "rtcstats.onconnectionstatechange" || p.Kind == "rtcstats.oniceconnectionstatechange" {
			mark(at, p.Reason)
		} else {
			mark(at, p.Kind)
		}
		if p.Kind == "networkTrace" {
			if p.Detail.Freeze >= 200 {
				mark(at, "freeze")
			}
			if !opts.AlignClocks && p.Detail.Uncertainty > 0 && (ref.Uncertainty == 0 || p.Detail.Uncertainty < ref.Uncertainty) {
				ref.Clock, ref.Uncertainty = p.Detail.Clock, p.Detail.Uncertainty
			}
		}
		switch p.Kind {
		case "network":
			if opts.Handoffs && (p.Reason == "wifi" || p.Reason == "cellular") && at+lead < plan.Duration {
				if firstNet == "" {
					firstNet = p.Reason
				}
				if lastNet != "" && lastNet != p.Reason {
					switches = append(switches, scenario.Change{At: lead + at, Peer: "viewer", Path: []string{p.Reason, "access"}, Rebind: true})
				}
				lastNet = p.Reason
			}
			if p.Reason == "offline" || p.Reason == "none" {
				if offline < 0 {
					offline = at
				}
			}
			if (p.Reason == "online" || p.Reason == "wifi" || p.Reason == "cellular") && offline >= 0 {
				if at > offline {
					outages = append(outages, interruption{offline, at, false})
				}
				offline = -1
			}
		case "reconnecting", "signalReconnecting", "resume_start", "full_reconnect", "ws_reconnect":
			if reconnect < 0 {
				ref.Reconnects++
				reconnect = at
				signalOnly = true
			}
			if p.Kind == "reconnecting" || p.Kind == "full_reconnect" {
				signalOnly = false
			}
		case "reconnected", "participant_resumed":
			if p.Kind == "reconnected" {
				ref.Recovery = max(ref.Recovery, p.Duration)
			}
			if reconnect >= 0 && at > reconnect {
				if opts.EstimateInterruptions {
					// Do not force a reconnect event. Exercise a shorter hypothesized
					// outage and leave actual retry timing up to the real client.
					guesses = append(guesses, interruption{reconnect, reconnect + max(1, (at-reconnect)/2), signalOnly})
				}
				reconnect = -1
			}
		case "sample", "networkTrace":
			if (p.Dir != "up" && p.Dir != "down") || p.Source == "data" || p.Source == "signal" || (p.Origin != "client" && p.Origin != "sfu") || p.Kind == "networkTrace" && p.Origin != "client" {
				continue
			}
			idx := 0
			if p.Dir == "down" {
				idx = 1
			} else {
				hasUp = true
			}
			start := max(0, at-int(max(1, p.Duration)))
			end := min(trace.Duration, max(at, start+1))
			if end <= start {
				continue
			}
			ref.Points++
			if p.Kind == "networkTrace" {
				ref.HighRate++
			}
			ref.MaxFreeze = max(ref.MaxFreeze, int(p.Detail.Freeze))
			for i := start / step; i < len(bins) && i*step < end; i++ {
				overlap := min(end, (i+1)*step) - max(start, i*step)
				bins[i][idx].update(p, float64(overlap)/float64(max(1, p.Duration)))
			}
		}
	}
	if offline >= 0 && offline < trace.Duration {
		outages = append(outages, interruption{offline, trace.Duration, false})
	}
	ref.ExplicitOutages = len(outages)
	for _, g := range guesses {
		overlap := false
		for _, o := range outages {
			if o.from < g.to && g.from < o.to {
				overlap = true
				break
			}
		}
		if !overlap {
			outages = append(outages, g)
			ref.Inferred++
		}
	}
	if ref.Points == 0 && len(outages) == 0 && len(switches) == 0 {
		return none, errors.New("no usable measurements or paired outage events; missing samples do not prove network loss")
	}
	if hasUp {
		plan.Peers[0].Role = "duplex"
		plan.Peers[1].Role = "duplex"
	}
	if len(outages) > 150 {
		return none, errors.New("too many interruptions; trim the trace")
	}
	link := "wifi"
	if len(switches) > 0 {
		link = "access"
		ref.Handoffs = len(switches)
		plan.Peers[1].Path = []string{firstNet, link}
		plan.Links = append(plan.Links, scenario.Link{ID: "cellular"}, scenario.Link{ID: link})
	}
	ticks := []int{trace.Duration}
	for i, pair := range bins {
		ticks = append(ticks, i*step)
		if pair[0].priority == 0 && pair[1].priority == 0 {
			ref.MissingMs += min(step, trace.Duration-i*step)
		}
	}
	for _, o := range outages {
		ticks = append(ticks, o.from, o.to)
	}
	slices.Sort(ticks)
	var prevUp, prevDown scenario.Profile
	var prevSignal bool
	for _, t := range slices.Compact(ticks) {
		if t+lead >= plan.Duration {
			break
		}
		var up, down scenario.Profile
		signal := false
		if t < trace.Duration {
			pair := bins[t/step]
			if opts.EstimateRate && (pair[0].available > 0 || pair[1].available > 0) {
				ref.EstimatedRate = true
			}
			up = pair[0].profile(opts)
			down = pair[1].profile(opts)
			rtt := max(pair[0].rtt, pair[1].rtt)
			up.Delay = int(math.Round(min(3000, rtt/2)))
			down.Delay = up.Delay
			ref.PeakRTT = max(ref.PeakRTT, rtt)
			ref.PeakJitter = max(ref.PeakJitter, pair[0].jitter, pair[1].jitter)
			ref.PeakLoss = max(ref.PeakLoss, up.Loss, down.Loss)
			for _, o := range outages {
				if t >= o.from && t < o.to {
					signal = true
					if !o.signalOnly {
						up = scenario.Profile{Block: true}
						down = scenario.Profile{Block: true}
					}
				}
			}
		}
		if up == prevUp && down == prevDown && signal == prevSignal {
			continue
		}
		change := scenario.Change{At: lead + t, Link: link}
		if up != prevUp {
			change.Up = &up
		}
		if down != prevDown {
			change.Down = &down
		}
		if signal != prevSignal {
			change.Signal = scenario.Bool(signal)
		}
		plan.Timeline = append(plan.Timeline, change)
		prevUp, prevDown, prevSignal = up, down, signal
	}
	if len(switches) > 0 {
		plan.Timeline = append(plan.Timeline, switches...)
		sort.SliceStable(plan.Timeline, func(i, j int) bool { return plan.Timeline[i].At < plan.Timeline[j].At })
	}
	if len(plan.Timeline) > scenario.MaxChanges {
		return none, errors.New("too many changes: increase stepMs or shorten the window")
	}
	return plan, plan.Validate()
}
