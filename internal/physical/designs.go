package physical

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Save the current design and recovery points in a single atomic rename.
// Older installations stored just Topology at the root of this file.
type designFile struct {
	Topology
	Saved    int64         `json:"saved,omitempty"`
	Previous []SavedDesign `json:"previous,omitempty"`
}

type SavedDesign struct {
	Design
	Saved int64 `json:"saved"`
}

type Version struct {
	Revision    uint64 `json:"revision"`
	Saved       int64  `json:"saved"`
	Devices     int    `json:"devices"`
	Connections int    `json:"connections"`
}

func (c *Controller) readDesigns() error {
	var f designFile
	if err := readLimitedJSON(filepath.Join(c.dir, "topology.json"), &f, 64<<20); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errors.New("invalid physical topology on disk")
	}
	if f.Revision < 1 || f.Topology.Validate() != nil || len(f.Previous) > VersionLimit {
		return errors.New("invalid physical topology on disk")
	}
	last := f.Revision
	for _, v := range f.Previous {
		if _, err := Analyze(v.Design); err != nil || v.Revision < 1 || v.Revision >= last {
			return errors.New("invalid saved physical design")
		}
		last = v.Revision
	}
	c.topology, c.saved, c.versions = f.Topology, f.Saved, f.Previous
	return nil
}

func (c *Controller) saveTopology(t Topology) (Topology, error) {
	if c.callBusy() {
		return Topology{}, errors.New("cannot change topology during a call")
	}
	if c.closed || c.active != nil || c.deployments.Pending != nil {
		return Topology{}, errors.New("cannot change topology during a run or deployment")
	}
	if t.Revision != c.topology.Revision {
		return Topology{}, errors.New("topology changed, refresh and try again")
	}
	if err := t.Validate(); err != nil {
		return Topology{}, err
	}
	t.Revision++
	previous := append([]SavedDesign{{Design: DesignFrom(c.topology), Saved: c.saved}}, c.versions...)
	f := designFile{t, time.Now().UnixMilli(), previous[:min(len(previous), VersionLimit)]}
	if persist(filepath.Join(c.dir, "topology.json"), f) != nil {
		return Topology{}, errors.New("could not save topology")
	}
	c.topology, c.saved, c.versions = f.Topology, f.Saved, f.Previous
	c.recent = nil
	return c.topology, nil
}

func (c *Controller) SaveDesign(d Design) (Topology, error) {
	layout, err := Analyze(d)
	if err != nil {
		return Topology{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveTopology(layout.Topology)
}

func (c *Controller) Version(revision uint64) (SavedDesign, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if revision == c.topology.Revision {
		return SavedDesign{DesignFrom(c.topology), c.saved}, nil
	}
	for _, v := range c.versions {
		if v.Revision == revision {
			return v, nil
		}
	}
	return SavedDesign{}, errors.New("design version not found")
}

func (c *Controller) Restore(revision, version uint64) (Topology, error) {
	v, err := c.Version(version)
	if err != nil {
		return Topology{}, err
	}
	if v.Revision >= revision {
		return Topology{}, errors.New("select an earlier design to restore")
	}
	v.Revision = revision
	return c.SaveDesign(v.Design)
}

type DeviceEdit struct {
	Revision uint64 `json:"revision"`
	Device   Device `json:"device"`
	Detach   bool   `json:"detach,omitempty"`
}

func (c *Controller) ChangeDevice(id, action string, q DeviceEdit) (Topology, error) {
	c.mu.Lock()
	d := DesignFrom(c.topology)
	c.mu.Unlock()
	if d.Revision != q.Revision {
		return Topology{}, errors.New("topology changed, refresh and try again")
	}
	d, err := EditDevice(d, id, action, q.Device, q.Detach)
	if err != nil {
		return Topology{}, err
	}
	return c.SaveDesign(d)
}

type DeviceView struct {
	Device
	Connections []Cable `json:"connections"`
	Revision    uint64  `json:"revision"`
}

func (c *Controller) Device(id string) (DeviceView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := DesignFrom(c.topology)
	dev, ok := d.Network.lookup(id)
	if !ok {
		return DeviceView{}, errors.New("device not found")
	}
	cables := slices.DeleteFunc(slices.Clone(d.Network.Connections), func(c Cable) bool { return c.From != id && c.To != id })
	return DeviceView{dev, cables, d.Revision}, nil
}
