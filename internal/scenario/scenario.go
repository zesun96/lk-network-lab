// Package scenario describes virtual paths from real test clients to the lab SFU.
// The format contains no host addresses, commands, credentials or device names.
package scenario

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
)

const MaxDuration = 300000
const MaxClients = 8
const MaxChanges = 800

type Profile struct {
	Opportunities *Opportunities `json:"opportunities,omitempty"`
	Delay         int            `json:"delayMs,omitempty"`
	Jitter        int            `json:"jitterMs,omitempty"`
	Loss          float64        `json:"lossPct,omitempty"`
	Burst         int            `json:"burstPackets,omitempty"`
	Rate          int            `json:"kbps,omitempty"`
	Queue         int            `json:"queueMs,omitempty"`
	Reorder       float64        `json:"reorderPct,omitempty"`
	Duplicate     float64        `json:"duplicatePct,omitempty"`
	Block         bool           `json:"blocked,omitempty"`
}

type Link struct {
	ID     string  `json:"id"`
	Up     Profile `json:"up"`
	Down   Profile `json:"down"`
	Signal bool    `json:"signalBlocked,omitempty"`
}

type Peer struct {
	ID   string   `json:"id"`
	Role string   `json:"role"`
	Path []string `json:"path"`
}

// Change applies at an offset from first media. A supplied direction replaces
// that direction's entire profile. Omitted directions keep their previous state.
type Change struct {
	At     int      `json:"atMs"`
	Link   string   `json:"link,omitempty"`
	Up     *Profile `json:"up,omitempty"`
	Down   *Profile `json:"down,omitempty"`
	Signal *bool    `json:"signalBlocked,omitempty"`
	Peer   string   `json:"peer,omitempty"`
	Path   []string `json:"path,omitempty"`
	Rebind bool     `json:"rebind,omitempty"`
	Action string   `json:"action,omitempty"`
}

type Mark struct {
	At    int    `json:"atMs"`
	Event string `json:"event"`
}

// ClockAlignment describes a constant correction applied only to client rows.
// Entries are ordered by participant selection and contain no device IDs.
type ClockAlignment struct {
	Shift       int64 `json:"shiftMs"`
	Uncertainty int64 `json:"uncertaintyMs"`
	Samples     int   `json:"samples"`
}

// Reference records measured evidence. These values never force SDK events.
type Reference struct {
	Alignment     []ClockAlignment `json:"alignment,omitempty"`
	GroupSize     int              `json:"groupSize,omitempty"`
	Step          int              `json:"stepMs,omitempty"`
	Handoffs      int              `json:"handoffs,omitempty"`
	Lead          int              `json:"leadMs"`
	Duration      int              `json:"durationMs"`
	Marks         []Mark           `json:"marks,omitempty"`
	EstimatedRate bool             `json:"estimatedRate,omitempty"`
	Clock         int64            `json:"clockMs,omitempty"`
	Uncertainty   int64            `json:"uncertaintyMs,omitempty"`

	Points          int     `json:"points"`
	HighRate        int     `json:"highRate"`
	MissingMs       int     `json:"missingMs"`
	PeakRTT         float64 `json:"peakRtt"`
	PeakJitter      float64 `json:"peakJitter"`
	PeakLoss        float64 `json:"peakLoss"`
	Reconnects      int     `json:"reconnects"`
	Recovery        int64   `json:"recoveryMs"`
	ExplicitOutages int     `json:"explicitOutages"`
	Inferred        int     `json:"inferred"`
	MaxFreeze       int     `json:"maxFreezeMs"`
}

type Plan struct {
	Reference *Reference `json:"reference,omitempty"`
	Version   int        `json:"version"`
	Name      string     `json:"name"`
	Duration  int        `json:"durationMs"`
	Seed      int64      `json:"seed"`
	Peers     []Peer     `json:"peers"`
	Links     []Link     `json:"links"`
	Timeline  []Change   `json:"timeline"`
}

func Decode(data []byte) (Plan, error) {
	var p Plan
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	if d.Decode(new(any)) != io.EOF {
		return p, errors.New("expected exactly one scenario")
	}
	return p, p.Validate()
}

// Valid checks bounds for a live link update as well as an offline scenario.
func (p Profile) Valid() bool { return p.valid() }

func (p Profile) valid() bool {
	return (p.Opportunities == nil || p.Rate == 0 && p.Opportunities.Validate() == nil) && p.Delay >= 0 && p.Delay <= 3000 && p.Jitter >= 0 && p.Jitter <= 1000 && p.Loss >= 0 && p.Loss <= 100 && p.Burst >= 0 && p.Burst <= 200 && p.Rate >= 0 && p.Rate <= 1000000 && p.Queue >= 0 && p.Queue <= 3000 && p.Reorder >= 0 && p.Reorder <= 100 && p.Duplicate >= 0 && p.Duplicate <= 50
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidMark(kind string) bool {
	switch kind {
	case "connected", "disconnected", "reconnecting", "signalReconnecting", "reconnected", "resume_start", "full_reconnect", "ws_reconnect", "resume_failed", "participant_resumed", "offline", "online", "wifi", "cellular", "none", "background", "active", "inactive", "failed", "poor", "lost", "freeze":
		return true
	}
	return false
}

func ValidID(s string) bool {
	return idPattern.MatchString(s) && s != "constructor" && s != "prototype" && s != "sfu"
}

func (p Plan) Validate() error {
	if p.Version != 1 || len(strings.TrimSpace(p.Name)) == 0 || len(p.Name) > 160 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
		return errors.New("expected version 1 and a short scenario name")
	}
	if p.Duration < 3000 || p.Duration > MaxDuration || p.Seed < 0 || p.Seed > 1<<53-1 {
		return errors.New("duration must be 3000..300000 ms and seed a nonnegative safe integer")
	}
	if len(p.Peers) < 2 || len(p.Peers) > MaxClients || len(p.Links) < 1 || len(p.Links) > 24 || len(p.Timeline) > MaxChanges {
		return errors.New("need 2..8 clients, 1..24 links and at most 800 changes")
	}
	if p.opportunityCount() > MaxOpportunities {
		return errors.New("too many delivery timestamps for one plan")
	}
	if r := p.Reference; r != nil {
		if r.GroupSize != 0 && r.GroupSize != 2 && r.GroupSize != 3 {
			return errors.New("invalid reference group size")
		}
		if len(r.Alignment) > 0 && len(r.Alignment) != max(1, r.GroupSize) {
			return errors.New("clock correction must cover every participant")
		}
		for _, a := range r.Alignment {
			if a.Shift < -10000 || a.Shift > 10000 || a.Uncertainty < 1 || a.Uncertainty > 130 || a.Samples < 2 || a.Samples > 12000 {
				return errors.New("invalid clock correction")
			}
		}
		if r.Step < 0 || r.Step > 5000 || r.Handoffs < 0 || r.Handoffs > MaxChanges || r.Duration < 1 || r.Duration > MaxDuration || r.Lead < 0 || r.Lead > p.Duration-r.Duration || len(r.Marks) > 512 || r.MissingMs < 0 || r.MissingMs > r.Duration || r.Points < 0 || r.Points > 12000 || r.HighRate < 0 || r.HighRate > r.Points || r.PeakLoss < 0 || r.PeakLoss > 100 || r.PeakRTT < 0 || r.PeakJitter < 0 || r.MaxFreeze < 0 || r.Recovery < 0 || r.Reconnects < 0 || r.Inferred < 0 || r.ExplicitOutages < 0 {
			return errors.New("invalid reference or scenario shorter than capture")
		}
		for _, m := range r.Marks {
			if m.At < 0 || m.At > p.Duration || !ValidMark(m.Event) {
				return errors.New("invalid observation marker")
			}
		}
	}
	links := map[string]bool{}
	for _, l := range p.Links {
		if !ValidID(l.ID) || links[l.ID] || !l.Up.valid() || !l.Down.valid() {
			return fmt.Errorf("invalid or duplicate link or profile %q", l.ID)
		}
		links[l.ID] = true
	}
	pathOK := func(path []string) bool {
		if len(path) == 0 || len(path) > 8 {
			return false
		}
		seen := map[string]bool{}
		for _, id := range path {
			if !links[id] || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}
	peers := map[string]bool{}
	publishers, receivers, duplex := 0, 0, 0
	for _, c := range p.Peers {
		if !ValidID(c.ID) || peers[c.ID] || links[c.ID] || !pathOK(c.Path) || (c.Role != "publisher" && c.Role != "subscriber" && c.Role != "duplex") {
			return fmt.Errorf("invalid or duplicate client or path %q", c.ID)
		}
		peers[c.ID] = true
		if c.Role != "publisher" {
			receivers++
		}
		if c.Role == "duplex" {
			duplex++
		}
		if c.Role != "subscriber" {
			publishers++
		}
	}
	if publishers == 0 || receivers == 0 || duplex > 0 && publishers < 2 || publishers > 3 {
		return errors.New("need 1..3 publishers and at least one subscriber")
	}
	last := 0
	for i, e := range p.Timeline {
		if e.At < last || e.At >= p.Duration {
			return fmt.Errorf("change %d must be ordered within the scenario", i)
		}
		last = e.At
		if e.Link != "" {
			if !links[e.Link] || e.Peer != "" || e.Path != nil || e.Rebind || e.Action != "" || e.Up == nil && e.Down == nil && e.Signal == nil || e.Up != nil && !e.Up.valid() || e.Down != nil && !e.Down.valid() {
				return fmt.Errorf("invalid link change %d", i)
			}
		} else {
			if !peers[e.Peer] || e.Up != nil || e.Down != nil || e.Signal != nil || e.Path != nil && !pathOK(e.Path) || e.Path == nil && !e.Rebind && e.Action == "" {
				return fmt.Errorf("invalid client change %d", i)
			}
			if e.Action != "" && e.Action != "signal-reconnect" && e.Action != "full-reconnect" {
				return fmt.Errorf("unknown SDK action at change %d", i)
			}
		}
	}
	return nil
}

// Fingerprint excludes the display name so renaming does not invalidate comparisons.
func (p Plan) Fingerprint() string {
	p.Name = ""
	p.Reference = nil
	if len(p.Timeline) == 0 {
		p.Timeline = nil
	}
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}
