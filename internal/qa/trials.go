package qa

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"lk-network-lab/internal/network"
	"lk-network-lab/internal/scenario"
)

// Store only the compiled network condition. Raw observations, RTC tokens,
// invitation codes and untrusted log text never enter a trial report.
type recipe struct {
	Injection
	Derived *scenario.Plan `json:"derived,omitempty"`
}
type trialSummary struct {
	ID       string `json:"id"`
	Actor    string `json:"actor"`
	Join     string `json:"joinId"`
	User     string `json:"user"`
	Room     string `json:"room"`
	Mode     string `json:"mode"`
	Name     string `json:"condition"`
	Shared   bool   `json:"shared"`
	Started  int64  `json:"started"`
	Duration int64  `json:"durationMs"`
	End      int64  `json:"end,omitempty"`
	Reason   string `json:"reason"`
	Blocked  int64  `json:"blocked"`
	Lost     int64  `json:"lost"`
	Overflow int64  `json:"overflow"`
}
type trial struct {
	trialSummary
	Recipe  recipe           `json:"recipe"`
	Planned []int            `json:"plannedMs"`
	Applied []int64          `json:"appliedMs"`
	Rebound int              `json:"rebound"`
	Up      network.Counters `json:"up"`
	Down    network.Counters `json:"down"`
}
type trialBook struct {
	mu      sync.Mutex
	dir     string
	records []trialSummary
}

func openTrials(dir string) (*trialBook, error) {
	b := &trialBook{dir: filepath.Join(dir, "conditions")}
	if err := os.MkdirAll(b.dir, 0700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(b.dir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(b.dir, f.Name()))
		if err != nil {
			return nil, err
		}
		var x trial
		if json.Unmarshal(raw, &x) != nil || !scenario.ValidID(x.ID) || f.Name() != x.ID+".json" {
			return nil, errors.New("invalid QA condition report")
		}
		if x.Reason == "active" {
			x.Reason = "interrupted"
			if err := writeJSON(b.path(x.ID), x); err != nil {
				return nil, err
			}
		}
		b.records = append(b.records, x.trialSummary)
	}
	slices.SortFunc(b.records, func(a, c trialSummary) int { return int(c.Started - a.Started) })
	return b, nil
}
func (b *trialBook) path(id string) string { return filepath.Join(b.dir, id+".json") }
func (b *trialBook) list() []trialSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.records)
}
func (b *trialBook) get(id string) (trial, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var x trial
	for _, r := range b.records {
		if r.ID == id {
			raw, err := os.ReadFile(b.path(id))
			if err != nil {
				return x, err
			}
			if err = json.Unmarshal(raw, &x); err != nil {
				return x, err
			}
			if x.ID != id {
				return trial{}, errInvalid
			}
			return x, nil
		}
	}
	return x, os.ErrNotExist
}
func (b *trialBook) save(x trial) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := writeJSON(b.path(x.ID), x); err != nil {
		return err
	}
	for i, r := range b.records {
		if r.ID == x.ID {
			b.records[i] = x.trialSummary
			return nil
		}
	}
	b.records = append([]trialSummary{x.trialSummary}, b.records...)
	// Active entries stay addressable until restoration, even when the oldest
	// entry is active and many short-lived conditions finish after it.
	for i := len(b.records) - 1; i >= 0 && len(b.records) > 128; i-- {
		if b.records[i].Reason == "active" {
			continue
		}
		if err := os.Remove(b.path(b.records[i].ID)); err != nil && !os.IsNotExist(err) {
			continue
		}
		b.records = slices.Delete(b.records, i, i+1)
	}
	return nil
}

func (c *call) counters(shared bool) (network.Counters, network.Counters) {
	link := c.link
	if shared {
		link = "branch"
	}
	snap := c.branch.fabric.Snapshot(false)
	return snap.Links[link+"/up"], snap.Links[link+"/down"]
}
func difference(after, before network.Counters) network.Counters {
	return network.Counters{
		Packets: after.Packets - before.Packets, Bytes: after.Bytes - before.Bytes,
		Scheduled: after.Scheduled - before.Scheduled, Exhausted: after.Exhausted - before.Exhausted,
		Lost: after.Lost - before.Lost, Blocked: after.Blocked - before.Blocked,
		Overflow: after.Overflow - before.Overflow, Duplicated: after.Duplicated - before.Duplicated, Reordered: after.Reordered - before.Reordered,
	}
}
func (m *paths) beginTrial(c *call, e *effect, q Injection, plan *scenario.Plan, admin bool) error {
	// Reconstruct a minimal recipe from validated input. Presets may not carry
	// unused custom fields through to history or to a later operator replay.
	actor := c.seat.ID
	if admin {
		actor = "operator"
	}
	settings := Injection{Name: e.name, Shared: q.Shared, Seconds: q.Seconds}
	if plan != nil {
		settings.Seconds = 0
	}
	if q.Name == "slots" || q.Name == "custom" {
		settings = q
		settings.Join = ""
	}
	x := &trial{trialSummary: trialSummary{
		ID: "n" + random(10), Actor: actor, Join: c.id, User: c.seat.ID, Mode: c.seat.Mode, Room: c.seat.Room, Name: e.name, Shared: q.Shared,
		Started: e.start.UnixMilli(), Duration: e.end.Sub(e.start).Milliseconds(), Reason: "active",
	}, Recipe: recipe{settings, plan}}
	for _, change := range e.changes {
		x.Planned = append(x.Planned, change.At)
	}
	if err := m.book.save(*x); err != nil {
		return errors.New("cannot save QA network condition")
	}
	e.record = x
	return nil
}
func (m *paths) finishTrial(c *call, e *effect, reason string) {
	if e == nil || e.record == nil {
		return
	}
	x := e.record
	up, down := c.counters(x.Shared)
	x.Up = difference(up, e.baseUp)
	x.Down = difference(down, e.baseDown)
	x.Blocked = x.Up.Blocked + x.Down.Blocked
	x.Lost = x.Up.Lost + x.Down.Lost
	x.Overflow = x.Up.Overflow + x.Down.Overflow
	x.End = time.Now().UnixMilli()
	x.Reason = reason
	x.Rebound = e.rebound
	if err := m.book.save(*x); err != nil {
		m.log("system", "condition-persistence-failed", x.ID)
	}
}
