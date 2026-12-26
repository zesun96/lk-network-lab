package result

import (
	"errors"
	"math"
	"slices"
)

type Group struct {
	Build          string  `json:"build"`
	Revision       string  `json:"revision,omitempty"`
	Peer           string  `json:"peer"`
	Runs           int     `json:"runs"`
	Flowing        int     `json:"flowing"`
	Reconnects     int     `json:"reconnects"`
	Recovered      int     `json:"recovered"`
	GapP50         int64   `json:"gapP50"`
	GapP95         int64   `json:"gapP95"`
	RecoveryP95    int64   `json:"recoveryP95"`
	MeanNacks      float64 `json:"meanNacks"`
	MeanRTX        float64 `json:"meanRTX"`
	PeakRTT        float64 `json:"peakRtt"`
	gaps, recovery []int64
}

// Percentiles use nearest ranks over the worst event for each trial.
// Trials with no recovery do not count as zero-latency recoveries.
func percent(v []int64, f float64) int64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return v[int(math.Ceil(float64(len(v))*f))-1]
}
func Compare(list []Summary) ([]*Group, error) {
	if len(list) == 0 {
		return nil, errors.New("select at least one run")
	}
	groups := map[[3]string]*Group{}
	seen := map[string]bool{}
	var out []*Group
	for _, s := range list {
		if seen[s.ID] {
			return nil, errors.New("duplicate run")
		}
		seen[s.ID] = true
		if s.Fingerprint != list[0].Fingerprint {
			return nil, errors.New("comparison requires identical paths, timeline and seed")
		}
		for peer, q := range s.Quality {
			if q == nil {
				return nil, errors.New("missing measurements")
			}
			key := [3]string{s.Build, s.Revision, peer}
			g := groups[key]
			if g == nil {
				g = &Group{Build: s.Build, Revision: s.Revision, Peer: peer}
				groups[key] = g
				out = append(out, g)
			}
			g.Runs++
			if q.Flowing {
				g.Flowing++
			}
			g.Reconnects += q.Reconnects
			g.Recovered += q.Recovered
			g.PeakRTT = max(g.PeakRTT, q.RTT)
			g.gaps = append(g.gaps, q.MaxFrameGap)
			if q.Recovered > 0 {
				g.recovery = append(g.recovery, q.RecoveryMs)
			}
			g.MeanNacks += float64(q.Nacks)
			g.MeanRTX += float64(q.RTX)
		}
	}
	for _, g := range out {
		g.GapP50 = percent(g.gaps, .5)
		g.GapP95 = percent(g.gaps, .95)
		g.RecoveryP95 = percent(g.recovery, .95)
		g.MeanNacks /= float64(g.Runs)
		g.MeanRTX /= float64(g.Runs)
	}
	slices.SortFunc(out, func(a, b *Group) int {
		return slices.Compare([]string{a.Peer, a.Build, a.Revision}, []string{b.Peer, b.Build, b.Revision})
	})
	return out, nil
}
