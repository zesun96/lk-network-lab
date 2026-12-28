package physnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"

	"lk-network-lab/internal/scenario"
)

func (e *Engine) acquire() error {
	if e.lock != nil {
		return errors.New("another test is active")
	}
	if err := os.MkdirAll(e.dir, 0700); err != nil {
		return err
	}
	dir, err := os.Lstat(e.dir)
	if err != nil {
		return err
	}
	if !dir.IsDir() || !trusted(dir) {
		return errors.New("gateway state must be a dedicated directory owned by the service and not writable by others")
	}
	f, err := os.OpenFile(filepath.Join(e.dir, "physnet.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = lock(f); err != nil {
		f.Close()
		return errors.New("gateway lease in use")
	}
	e.lock = f
	return nil
}

func (e *Engine) release() {
	e.lock.Close()
	e.lock = nil
}

// Journal the unpredictable IFB names before creation, then record clsact
// ownership before attaching any filters. No executable arguments are saved.
func (e *Engine) save(l *lease) error {
	return e.writeJournal(e.path(), l)
}

func (e *Engine) writeJournal(path string, l any) error {
	tmp, err := os.CreateTemp(e.dir, ".lease-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(l); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

var leaseID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// Recover reverts an interrupted run using only its local journal. In
// particular, credential rotation and invalid enrollment files must never
// prevent ExecStopPost from restoring the dataplane.
func Recover(ctx context.Context, stateDir string) error {
	if stateDir == "" {
		return errors.New("missing gateway state directory")
	}
	dir, err := filepath.Abs(stateDir)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return (&Engine{dir: dir, run: command}).Clear(ctx)
}

func (e *Engine) loadLease() (*lease, error) {
	info, err := os.Lstat(e.path())
	if err != nil {
		return nil, err
	}
	invalid := errors.New("invalid saved gateway lease")
	if !info.Mode().IsRegular() || !trusted(info) || info.Size() > 4096 {
		return nil, invalid
	}
	data, err := os.ReadFile(e.path())
	if err != nil {
		return nil, err
	}
	l := &lease{}
	if json.Unmarshal(data, l) != nil || !leaseID.MatchString(l.ID) || !validInterface(l.Interface) || l.Index <= 1 || !scenario.ValidID(l.Target.Port) {
		return nil, invalid
	}
	// This private v1 journal has only one writer. Reject duplicate keys,
	// missing fields, truncated arrays and unrecognized data before cleanup.
	expected, err := json.Marshal(l)
	if err != nil || !bytes.Equal(bytes.TrimSpace(data), expected) {
		return nil, invalid
	}
	if l.Target.Client != "" {
		ip, err := netip.ParseAddr(l.Target.Client)
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return nil, invalid
		}
	}
	// Only two states are committed: unallocated IFB indices before link
	// creation, or both verified indices before the first filter is installed.
	a, b := l.IFBIndex[0], l.IFBIndex[1]
	if l.Attached {
		if a <= 1 || b <= 1 || a == b || a == l.Index || b == l.Index {
			return nil, invalid
		}
	} else if a != 0 || b != 0 {
		return nil, invalid
	}
	return l, nil
}

// Clear is idempotent. Call it on startup to recover a previous unclean exit.
// A failure retains the journal for retry rather than reporting a false reset.
func (e *Engine) Clear(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lock == nil {
		if err := e.acquire(); err != nil {
			return err
		}
	}
	return e.clear(ctx)
}

func (e *Engine) clear(ctx context.Context) error {
	defer e.release()
	e.moving = nil
	if err := e.restorePort(ctx); err != nil {
		return err
	}
	l := e.active
	e.active = nil
	if l == nil {
		var err error
		l, err = e.loadLease()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	var links []link
	if err := e.read(ctx, &links, "ip", "-d", "link", "show"); err != nil {
		return err
	}
	if len(links) == 0 {
		return errors.New("could not verify gateway interfaces")
	}
	var test string
	var ifbs []string
	for _, v := range links {
		if v.Index == l.Index {
			if v.Name != l.Interface {
				return errors.New("test port changed during a physical run")
			}
			test = v.Name
		}
		if v.Name == l.device(0) || v.Name == l.device(1) {
			d := 0
			if v.Name == l.device(1) {
				d = 1
			}
			if v.Info.Kind != "ifb" || (l.IFBIndex[d] != 0 && v.Index != l.IFBIndex[d]) {
				return errors.New("refusing to remove an unrelated interface")
			}
			ifbs = append(ifbs, v.Name)
		}
	}
	if l.Attached && test != "" && len(ifbs) > 0 {
		if err := e.detach(ctx, l); err != nil {
			return err
		}
	}
	var removal error
	for _, name := range ifbs {
		if _, err := e.run(ctx, "ip", "link", "delete", "dev", name, "type", "ifb"); err != nil {
			removal = errors.Join(removal, err)
		}
	}
	if removal != nil {
		return removal
	}
	return os.Remove(e.path())
}

// A third party can add filters during a run. Remove only redirects whose
// actions refer to our IFBs. Keep clsact itself if any other rule remains.
func (e *Engine) detach(ctx context.Context, l *lease) error {
	var roots []qdisc
	if err := e.read(ctx, &roots, "tc", "qdisc", "show", "dev", l.Interface); err != nil {
		return err
	}
	attached := false
	for _, q := range roots {
		if q.Kind == "clsact" {
			attached = true
		}
	}
	if !attached {
		return nil
	}
	foreign := false
	for d, hook := range []string{"ingress", "egress"} {
		var entries []struct {
			Kind, Protocol string
			Pref, Chain    int
			Options        json.RawMessage
		}
		if err := e.read(ctx, &entries, "tc", "filter", "show", "dev", l.Interface, hook); err != nil {
			return err
		}
		for _, f := range entries {
			if f.Kind != "flower" || f.Chain != 0 || f.Protocol != "ip" || (f.Pref != 41410 && f.Pref != 41411) {
				foreign = true
				continue
			}
			// iproute2 also emits one header record per preference.
			if f.Options == nil {
				continue
			}
			var options struct {
				Handle  int
				Actions []struct {
					Kind  string
					ToDev string `json:"to_dev"`
				}
			}
			if err := json.Unmarshal(f.Options, &options); err != nil {
				return err
			}
			if options.Handle != 1 || len(options.Actions) != 1 || options.Actions[0].Kind != "mirred" || options.Actions[0].ToDev != l.device(d) {
				foreign = true
				continue
			}
			if _, err := e.run(ctx, "tc", "filter", "del", "dev", l.Interface, hook, "protocol", "ip", "pref", fmt.Sprint(f.Pref), "handle", "1", "flower"); err != nil {
				return err
			}
		}
	}
	if foreign {
		return nil
	}
	_, err := e.run(ctx, "tc", "qdisc", "del", "dev", l.Interface, "clsact")
	return err
}
