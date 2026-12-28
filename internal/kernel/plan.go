// Package kernel compiles scenario paths into private Linux routing trees.
// Interface names and addresses are assigned by the executor, never by clients.
package kernel

import (
	"errors"
	"fmt"
	"slices"

	"lk-network-lab/internal/scenario"
)

type Request struct {
	Scenario    scenario.Plan `json:"scenario"`
	Fallback    bool          `json:"fallback,omitempty"`
	TCP         bool          `json:"tcp,omitempty"`
	ProbeKbps   int           `json:"probeKbps,omitempty"`
	NAT         bool          `json:"nat"`
	Approximate bool          `json:"approximate"`
}
type Direction struct {
	Interface string `json:"interface"`
	Namespace string `json:"namespace"`
}
type Hop struct {
	ID     string    `json:"id"`
	Index  int       `json:"index"`
	Parent int       `json:"parent"`
	Users  int       `json:"users"`
	Up     Direction `json:"up"`
	Down   Direction `json:"down"`
}
type Tree struct {
	Hops       []Hop    `json:"hops"`
	Routes     [][]int  `json:"routes"`
	Namespaces int      `json:"namespaces"`
	Pairs      int      `json:"vethPairs"`
	Bridges    int      `json:"bridges"`
	Warnings   []string `json:"warnings"`
}

func node(i int) string { return fmt.Sprintf("lkn%d", i) }
func (t Tree) Index(id string) int {
	for _, h := range t.Hops {
		if h.ID == id {
			return h.Index
		}
	}
	return -1
}
func Compile(q Request) (Tree, error) {
	var t Tree
	p := q.Scenario
	if err := p.Validate(); err != nil {
		return t, err
	}
	if q.ProbeKbps < 0 || q.ProbeKbps > 4000 || q.ProbeKbps > 0 && q.ProbeKbps < 64 || q.ProbeKbps > 0 && q.TCP {
		return t, errors.New("optional UDP calibration stream requires 64..4000 kbps per subscriber in UDP mode")
	}
	if q.Fallback && !q.TCP {
		return t, errors.New("fallback must be validated on ICE/TCP")
	}
	if q.TCP {
		for _, e := range p.Timeline {
			if e.Path != nil || e.Rebind {
				return t, errors.New("forced ICE/TCP does not support UDP rebinding")
			}
		}
	}
	noSlots := errors.New("byte opportunity traces require the Go network scheduler")
	var burst bool
	for i, l := range p.Links {
		if l.Up.Opportunities != nil || l.Down.Opportunities != nil {
			return t, noSlots
		}
		t.Hops = append(t.Hops, Hop{ID: l.ID, Index: i + 1, Parent: -1})
		if l.Up.Burst > 1 || l.Down.Burst > 1 {
			burst = true
		}
	}
	t.Routes = make([][]int, len(p.Peers))
	users := map[string]bool{}
	use := func(i int, path []string) error {
		parent := 0
		for j := len(path) - 1; j >= 0; j-- {
			n := t.Index(path[j])
			h := &t.Hops[n-1]
			if h.Parent >= 0 && h.Parent != parent {
				return fmt.Errorf("link %s has multiple upstream parents", h.ID)
			}
			h.Parent = parent
			h.Up = Direction{"wan", node(n)}
			h.Down = Direction{fmt.Sprintf("d%d", n), node(parent)}
			key := fmt.Sprintf("%d/%d", i, n)
			if !users[key] {
				h.Users++
				users[key] = true
			}
			parent = n
		}
		if !slices.Contains(t.Routes[i], parent) {
			t.Routes[i] = append(t.Routes[i], parent)
		}
		return nil
	}
	for i, c := range p.Peers {
		if err := use(i, c.Path); err != nil {
			return t, err
		}
	}
	for _, e := range p.Timeline {
		if e.Up != nil && e.Up.Opportunities != nil || e.Down != nil && e.Down.Opportunities != nil {
			return t, noSlots
		}
		if e.Action != "" {
			return t, errors.New("SDK actions require the browser backend")
		}
		if (e.Rebind || e.Path != nil) && !q.NAT {
			return t, errors.New("path changes require the isolated NAT gateways")
		}
		if e.Path != nil {
			for i, c := range p.Peers {
				if c.ID == e.Peer {
					if err := use(i, e.Path); err != nil {
						return t, err
					}
				}
			}
		}
		if e.Up != nil && e.Up.Burst > 1 || e.Down != nil && e.Down.Burst > 1 {
			burst = true
		}
	}
	if burst {
		if !q.Approximate {
			return t, errors.New("fixed bursts have no exact NetEm mapping; opt into correlated loss or use the browser relay")
		}
		t.Warnings = append(t.Warnings, "NetEm uses Gilbert-Elliott loss with a target mean burst length. Individual bursts vary.")
	}
	for _, h := range t.Hops {
		if h.Parent < 0 {
			return t, fmt.Errorf("unused link %s", h.ID)
		}
	}
	t.Bridges = 1 + len(t.Hops)
	t.Namespaces = t.Bridges + len(p.Peers)*2 + 1
	t.Pairs = len(t.Hops) + len(p.Peers) + 1
	for _, p := range t.Routes {
		t.Pairs += len(p)
	}
	return t, nil
}

type Mapping struct {
	Peer    string `json:"peer"`
	Path    string `json:"path"`
	Address string `json:"address"`
	Ports   string `json:"ports,omitempty"`
	Epoch   int    `json:"epoch"`
	Packets int64  `json:"packets"`
}
type Endpoint struct {
	ProbeBytes      int64  `json:"probeBytes,omitempty"`
	ProbePackets    int64  `json:"probePackets,omitempty"`
	ProbeHoles      int64  `json:"probeHoles,omitempty"`
	ProbeReordered  int64  `json:"probeReordered,omitempty"`
	ProbeDuplicates int64  `json:"probeDuplicates,omitempty"`
	RTT             int64  `json:"probeRttMs,omitempty"`
	ID              string `json:"id"`
	State           string `json:"state"`
	Packets         int64  `json:"packets"`
	Bytes           int64  `json:"bytes"`
	Last            int64  `json:"lastMs"`
	Gap             int64  `json:"maxGapMs"`
	Reconnects      int    `json:"reconnects"`
	Recovered       int    `json:"recovered"`
	Published       bool   `json:"published"`
}
type Interval struct {
	At      int64      `json:"atMs"`
	Clients []Endpoint `json:"clients"`
}
type Applied struct {
	Index   int   `json:"index"`
	Planned int   `json:"scheduledMs"`
	Sent    int64 `json:"submittedMs"`
	Done    int64 `json:"confirmedMs"`
}
type Count struct {
	Packets int64 `json:"packets"`
	Bytes   int64 `json:"bytes"`
	Drops   int64 `json:"drops"`
	Blocked int64 `json:"blocked"`
}
type Result struct {
	UDPAttempts map[string]int64 `json:"udpAttempts,omitempty"`
	Backend     string           `json:"backend,omitempty"`
	Fingerprint string           `json:"fingerprint"`
	Mappings    []Mapping        `json:"mappings"`
	SignalDrops map[string]int64 `json:"signalDrops,omitempty"`
	Stopped     bool             `json:"stopped,omitempty"`
	Tree        Tree             `json:"tree"`
	Started     int64            `json:"started"`
	Windows     []Interval       `json:"windows"`
	Applied     []Applied        `json:"applied"`
	Links       map[string]Count `json:"links"`
	Warnings    []string         `json:"warnings"`
	Error       string           `json:"error,omitempty"`
	Released    bool             `json:"released"`
	SFUSamples  int              `json:"sfuSamples"`
	RTX         int64            `json:"rtx"`
	Nacks       int64            `json:"nacks"`
}
