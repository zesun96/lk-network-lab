package replay

import (
	"errors"

	"lk-network-lab/internal/scenario"
)

// alignClient operates on a sorted, private copy. Only dedicated ACK events
// count. Several media tracks can carry copies of a single timestamp estimate.
func alignClient(rows []Point, duration int64) (scenario.ClockAlignment, error) {
	var out scenario.ClockAlignment
	const padding = 5 // Allow millisecond rounding and small drift in a short export.
	lo, hi := int64(-20000), int64(20000)
	first, last := int64(-1), int64(-1)
	start, end := duration, int64(0)
	for _, p := range rows {
		if p.At < 0 || p.At > duration {
			return out, errors.New("invalid trace timing or counters")
		}
		if p.Origin != "client" {
			if p.Kind == "clockSync" || (p.Origin != "sfu" && p.Origin != "webhook" && p.Origin != "log") {
				return out, errors.New("clock alignment requires known event sources")
			}
			continue
		}
		start, end = min(start, p.At), max(end, p.At)
		if p.Kind != "clockSync" {
			continue
		}
		shift, u := p.Detail.Clock, p.Detail.Uncertainty
		if u < 1 || u > 1000 || shift < -10000 || shift > 10000 {
			return out, errors.New("clock measurement is invalid or exceeds ten seconds")
		}
		if u > 125 {
			continue
		}
		lo = max(lo, shift-u-padding)
		hi = min(hi, shift+u+padding)
		if lo > hi {
			return out, errors.New("clock measurements disagree across this interval. Try a shorter stable window")
		}
		// Replayed or duplicated observations do not improve coverage.
		if first < 0 {
			first = p.At
		}
		if last >= 0 {
			if p.At-last < 1000 {
				continue
			}
			if p.At-last > 60000 {
				return out, errors.New("clock measurements do not cover the capture")
			}
		}
		last = p.At
		out.Samples++
	}
	if out.Samples < 2 {
		return out, errors.New("need two independent clock measurements per client with uncertainty at most 125 ms")
	}
	if first-start > 30000 || end-last > 30000 {
		return out, errors.New("clock measurements do not cover the capture")
	}
	out.Shift = (lo + hi) / 2
	out.Uncertainty = max(int64(1), hi-out.Shift, out.Shift-lo)
	for i := range rows {
		if rows[i].Origin != "client" {
			continue
		}
		at := rows[i].At + out.Shift
		if at < 0 || at > duration {
			return out, errors.New("clock correction moves events outside the capture. Try a wider window")
		}
		rows[i].At = at
	}
	return out, nil
}
