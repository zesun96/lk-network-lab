package physnet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Only the local, root-maintained gateway file names physical interfaces.
// The controller receives logical port IDs and switch socket labels.
type LinuxBridge struct {
	Device    string       `json:"device"`
	Interface string       `json:"interface"`
	Ports     []AccessPort `json:"ports"`
}
type AccessPort struct {
	Label     string   `json:"label"`
	Interface string   `json:"interface"`
	Home      string   `json:"home"`
	Allow     []string `json:"allow"`
}
type Access struct {
	Device string   `json:"device"`
	Label  string   `json:"label"`
	Home   string   `json:"home"`
	Allow  []string `json:"allow"`
}
type Move struct {
	Device  string `json:"device"`
	Port    string `json:"port"`
	From    string `json:"from"`
	To      string `json:"to"`
	OldVLAN int    `json:"oldVlan"`
	NewVLAN int    `json:"newVlan"`
}

var alias = regexp.MustCompile("^[a-z][a-z0-9-]{0,19}$")
var socketLabel = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_./-]{0,31}$")

func (a Access) Valid() bool {
	if !alias.MatchString(a.Device) || !socketLabel.MatchString(a.Label) || !alias.MatchString(a.Home) || len(a.Allow) < 1 || len(a.Allow) > 7 {
		return false
	}
	seen := map[string]bool{a.Home: true}
	for _, id := range a.Allow {
		if !alias.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
func (a Access) Allows(m Move) bool {
	return a.Device == m.Device && a.Label == m.Port && a.Home == m.From && slices.Contains(a.Allow, m.To) &&
		m.OldVLAN != m.NewVLAN && validTag(m.OldVLAN) && validTag(m.NewVLAN)
}
func validTag(id int) bool { return id >= 1 && id <= 4094 }

func (b *LinuxBridge) Access() []Access {
	if b == nil {
		return nil
	}
	list := make([]Access, len(b.Ports))
	for i, p := range b.Ports {
		list[i] = Access{b.Device, p.Label, p.Home, slices.Clone(p.Allow)}
	}
	return list
}
func (b *LinuxBridge) validate(ports map[string]Port) error {
	if !validInterface(b.Interface) || len(b.Ports) < 1 || len(b.Ports) > 8 {
		return errors.New("invalid dedicated QA bridge")
	}
	used := map[string]bool{b.Interface: true}
	for _, p := range ports {
		if used[p.Interface] {
			return errors.New("the bridge cannot be a QA VLAN interface")
		}
		used[p.Interface] = true
	}
	labels := map[string]bool{}
	for i, a := range b.Access() {
		name := b.Ports[i].Interface
		key := strings.ToLower(a.Label)
		if !a.Valid() || !validInterface(name) || used[name] || labels[key] {
			return errors.New("invalid or duplicate bridge access port")
		}
		for _, id := range append(a.Allow, a.Home) {
			if _, ok := ports[id]; !ok {
				return errors.New("access port references an unknown test VLAN")
			}
		}
		used[name] = true
		labels[key] = true
	}
	return nil
}

func (e *Engine) movePath() string { return filepath.Join(e.dir, "access-v1.json") }
func (e *Engine) journalsClear() bool {
	for _, path := range []string{e.path(), e.movePath()} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// The target must be a VLAN subinterface of this bridge. A tagged trunk
// or an unrelated uplink cannot stand in for the access port.
func (e *Engine) layer3(ctx context.Context, id string) (int, error) {
	if _, err := e.check(ctx, Target{Port: id}); err != nil {
		return 0, err
	}
	var links []bridgeLink
	if err := e.read(ctx, &links, "ip", "-d", "link", "show", "dev", e.ports[id].Interface); err != nil {
		return 0, err
	}
	if len(links) != 1 || links[0].Name != e.ports[id].Interface || links[0].Parent != e.bridge.Interface || links[0].Info.Kind != "vlan" || !validTag(links[0].Info.Data.ID) {
		return 0, errors.New("test VLAN is outside the dedicated bridge")
	}
	return links[0].Info.Data.ID, nil
}

func (e *Engine) CheckBridge(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.bridge == nil {
		return nil
	}
	for _, p := range e.bridge.Ports {
		home, err := e.layer3(ctx, p.Home)
		if err != nil {
			return err
		}
		info, vid, err := e.inspect(ctx, e.bridge.Interface, p.Interface)
		if err != nil {
			return err
		}
		if err = e.isolated(ctx, info); err != nil {
			return err
		}
		if vid != home {
			return errors.New("bridge port is outside its home VLAN")
		}
		for _, target := range p.Allow {
			tag, err := e.layer3(ctx, target)
			if err != nil {
				return err
			}
			if tag == home {
				return errors.New("target must be another QA VLAN")
			}
		}
	}
	return nil
}

// Move owns the same process lock as a shaping job until Clear. Never add
// concurrent membership. A failed change restores the original PVID.
func (e *Engine) Move(ctx context.Context, m Move) (err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.IndexFunc(e.bridge.Access(), func(a Access) bool { return a.Allows(m) })
	if i < 0 {
		return errors.New("this VLAN move is not locally authorized")
	}
	if err = e.acquire(); err != nil {
		return err
	}
	if !e.journalsClear() {
		e.release()
		return errors.New("recover the previous test first")
	}
	defer func() {
		if err == nil {
			return
		}
		recovery, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err = errors.Join(err, e.clear(recovery))
	}()
	old, err := e.layer3(ctx, m.From)
	if err != nil {
		return err
	}
	next, err := e.layer3(ctx, m.To)
	if err != nil {
		return err
	}
	if old != m.OldVLAN || next != m.NewVLAN {
		return errors.New("gateway VLAN IDs have changed")
	}
	name := e.bridge.Ports[i].Interface
	info, vid, err := e.inspect(ctx, e.bridge.Interface, name)
	if err != nil {
		return err
	}
	if vid != old {
		return errors.New("unexpected current PVID")
	}
	if err = e.isolated(ctx, info); err != nil {
		return err
	}
	record := accessRecord{info, old, next}
	if err = e.writeJournal(e.movePath(), record); err != nil {
		return err
	}
	e.moving = &record
	if err = e.changePort(ctx, info, old, next); err != nil {
		return err
	}
	return e.isolated(ctx, info)
}

// VerifyMove checks the temporary state until the lease ends.
func (e *Engine) VerifyMove(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.moving
	if e.lock == nil || r == nil {
		return errors.New("no active port change")
	}
	id, vid, err := e.inspect(ctx, r.Identity.Bridge, r.Identity.Name)
	if err != nil {
		return err
	}
	if id != r.Identity || vid != r.After {
		return errors.New("unexpected state during temporary VLAN change")
	}
	return e.isolated(ctx, id)
}

func (e *Engine) changePort(ctx context.Context, info portIdentity, before, after int) error {
	verify := func(expected int) error {
		got, tag, err := e.inspect(ctx, info.Bridge, info.Name)
		if err != nil {
			return err
		}
		if got != info || tag != expected {
			return errors.New("unexpected bridge port identity or VLAN")
		}
		return nil
	}
	if err := verify(before); err != nil {
		return err
	}
	if before != 0 {
		if _, err := e.run(ctx, "bridge", "vlan", "del", "dev", info.Name, "vid", strconv.Itoa(before)); err != nil {
			return err
		}
		if err := verify(0); err != nil {
			return err
		}
	}
	if _, err := e.run(ctx, "bridge", "vlan", "add", "dev", info.Name, "vid", strconv.Itoa(after), "pvid", "untagged"); err != nil {
		return err
	}
	return verify(after)
}
