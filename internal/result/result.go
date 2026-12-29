// Package result keeps transport observations separate from injected conditions.
package result

import (
	"sort"

	"lk-network-lab/internal/network"
	"lk-network-lab/internal/scenario"
)

// Row is the allowlisted subset of the observer wire format used by the lab.
type Row struct {
	At       int64   `json:"at"`
	Peer     string  `json:"peer,omitempty"`
	Join     string  `json:"joinId,omitempty"`
	Origin   string  `json:"origin"`
	Kind     string  `json:"kind"`
	Reason   string  `json:"reason,omitempty"`
	Dir      string  `json:"dir,omitempty"`
	Source   string  `json:"source,omitempty"`
	Duration int64   `json:"duration,omitempty"`
	Bytes    int64   `json:"bytes,omitempty"`
	RTX      int64   `json:"rtx,omitempty"`
	Packets  int64   `json:"packets,omitempty"`
	Lost     int64   `json:"lost,omitempty"`
	Nacks    int64   `json:"nacks,omitempty"`
	PLI      int64   `json:"pli,omitempty"`
	RTT      float64 `json:"rtt,omitempty"`
	Jitter   float64 `json:"jitter,omitempty"`
	FPS      float64 `json:"fps,omitempty"`
}
type State struct {
	ID        string `json:"id"`
	SID       string `json:"sid,omitempty"`
	Frames    int64  `json:"frames"`
	LastFrame int64  `json:"lastFrame"`
	State     string `json:"state"`
	Gap       int64  `json:"gapMs,omitempty"`
}

type Interval struct {
	At      int              `json:"atMs"`
	Traffic network.Snapshot `json:"traffic"`
	Clients []State          `json:"clients"`
}
type Quality struct {
	Bytes       int64   `json:"bytes"`
	Nacks       int64   `json:"nacks"`
	PLI         int64   `json:"pli"`
	RTX         int64   `json:"rtx"`
	Lost        int64   `json:"lost"`
	Packets     int64   `json:"packets"`
	Samples     int     `json:"samples"`
	RTT         float64 `json:"rtt"`
	Jitter      float64 `json:"jitter"`
	Reconnects  int     `json:"reconnects"`
	Recovered   int     `json:"recovered"`
	RecoveryMs  int64   `json:"recoveryMs"`
	MaxFrameGap int64   `json:"maxFrameGapMs"`
	Frames      int64   `json:"frames"`
	Flowing     bool    `json:"flowingAtEnd"`
}
type Change struct {
	Index   int `json:"index"`
	Applied int `json:"appliedMs"`
	Rebound int `json:"rebound,omitempty"`
}
type Run struct {
	CaseID      string              `json:"caseId,omitempty"`
	Truncated   bool                `json:"truncated,omitempty"`
	ID          string              `json:"id"`
	Revision    string              `json:"revision,omitempty"`
	Build       string              `json:"build"`
	JS          string              `json:"jsVersion"`
	Browser     string              `json:"browser"`
	Fingerprint string              `json:"fingerprint"`
	Plan        scenario.Plan       `json:"scenario"`
	Start       int64               `json:"start"`
	End         int64               `json:"end"`
	Applied     []Change            `json:"applied"`
	Windows     []Interval          `json:"windows"`
	Rows        []Row               `json:"rows"`
	Quality     map[string]*Quality `json:"quality"`
	Dropped     int64               `json:"dropped"`
	Warnings    []string            `json:"warnings"`
}

func (r *Run) Compute() {
	r.Dropped = 0
	r.Warnings = []string{}
	if r.Truncated {
		r.Warnings = append(r.Warnings, "telemetry capacity reached; measurements incomplete")
	}
	sort.SliceStable(r.Rows, func(i, j int) bool { return r.Rows[i].At < r.Rows[j].At })
	r.Quality = map[string]*Quality{}
	for _, p := range r.Plan.Peers {
		r.Quality[p.ID] = &Quality{}
	}
	active := map[string]bool{}
	for _, e := range r.Rows {
		if e.At < r.Start || e.At > r.End {
			continue
		}
		q := r.Quality[e.Peer]
		if q == nil {
			continue
		}
		if e.Origin == "sfu" && e.Kind == "sample" && e.Dir == "down" && e.Source != "data" && e.Source != "signal" {
			q.RTX += e.RTX
		}
		if e.Origin != "client" {
			continue
		}
		switch e.Kind {
		case "reconnecting", "signalReconnecting":
			if !active[e.Peer] {
				q.Reconnects++
			}
			active[e.Peer] = true
		case "reconnected":
			if active[e.Peer] {
				q.Recovered++
				q.RecoveryMs = max(q.RecoveryMs, e.Duration)
			}
			active[e.Peer] = false
		case "sample":
			q.Samples++
			q.Bytes += e.Bytes
			q.Nacks += e.Nacks
			q.PLI += e.PLI
			q.Lost += e.Lost
			q.Packets += e.Packets
			q.RTT = max(q.RTT, e.RTT)
			q.Jitter = max(q.Jitter, e.Jitter)
		}
	}
	for _, w := range r.Windows {
		for _, c := range w.Clients {
			if q := r.Quality[c.ID]; q != nil {
				q.Frames = c.Frames
				q.MaxFrameGap = max(q.MaxFrameGap, c.Gap)
				q.Flowing = c.State == "connected" && c.LastFrame != 0 && r.Start+int64(w.At)-c.LastFrame < 1000
			}
		}
		for _, count := range w.Traffic.Links {
			r.Dropped += count.Lost + count.Blocked + count.Overflow + count.Exhausted
		}
	}
	for _, p := range r.Plan.Peers {
		q := r.Quality[p.ID]
		if p.Role == "publisher" {
			q.Flowing = q.Samples > 0
			continue
		}
		if !q.Flowing {
			r.Warnings = append(r.Warnings, p.ID+": video not flowing at end")
		}
		if q.Samples == 0 {
			r.Warnings = append(r.Warnings, p.ID+": no client stats in test window")
		}
	}
}
