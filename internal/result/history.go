package result

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"
)

// Reports belong to this directory only. Unknown files are never removed.
const MaxHistory = 60
const maxBytes = 256 << 20
const MaxRunSize = 48 << 20

var runName = regexp.MustCompile(`^[a-f0-9]{16}\.json$`)

type Summary struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Fingerprint string              `json:"fingerprint"`
	Build       string              `json:"build"`
	Revision    string              `json:"revision,omitempty"`
	Start       int64               `json:"start"`
	Duration    int                 `json:"durationMs"`
	Warnings    []string            `json:"warnings"`
	Quality     map[string]*Quality `json:"quality"`
	Dropped     int64               `json:"dropped"`
	size        int
}

func (r *Run) Summary() Summary {
	return Summary{ID: r.ID, Name: r.Plan.Name, Fingerprint: r.Fingerprint, Build: r.Build, Revision: r.Revision, Start: r.Start, Duration: r.Plan.Duration, Warnings: r.Warnings, Quality: r.Quality, Dropped: r.Dropped}
}

type History struct {
	mu   sync.RWMutex
	dir  string
	list []Summary
}

func Open(dir string) (*History, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	h := &History{dir: dir}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !runName.MatchString(e.Name()) {
			continue
		}
		data, err := h.Read(e.Name()[:16])
		if err != nil {
			return nil, err
		}
		r, err := Decode(data)
		if err != nil || r.ID+".json" != e.Name() {
			return nil, fmt.Errorf("invalid archived run %s", e.Name())
		}
		summary := r.Summary()
		summary.size = len(data)
		h.list = append(h.list, summary)
	}
	return h, h.limit()
}

func Decode(data []byte) (*Run, error) {
	var r Run
	if len(data) > MaxRunSize || json.Unmarshal(data, &r) != nil || !runName.MatchString(r.ID+".json") || r.Plan.Validate() != nil || r.Fingerprint != r.Plan.Fingerprint() || r.Start <= 0 || r.End < r.Start || r.Build == "" {
		return nil, errors.New("invalid trial or scenario fingerprint")
	}
	for _, p := range r.Plan.Peers {
		if r.Quality[p.ID] == nil {
			return nil, errors.New("missing participant results")
		}
	}
	return &r, nil
}
func (h *History) Read(id string) ([]byte, error) {
	if !runName.MatchString(id + ".json") {
		return nil, os.ErrNotExist
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	file, err := os.Open(filepath.Join(h.dir, id+".json"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxRunSize+1))
	if len(data) > MaxRunSize {
		return nil, errors.New("trial report exceeds storage limit")
	}
	return data, err
}

func (h *History) List() []Summary {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Clone(h.list)
}

func (h *History) limit() error {
	sort.SliceStable(h.list, func(i, j int) bool { return h.list[i].Start > h.list[j].Start })
	total := 0
	for _, s := range h.list {
		total += s.size
	}
	for len(h.list) > MaxHistory || total > maxBytes {
		end := len(h.list) - 1
		oldest := h.list[end]
		if err := os.Remove(filepath.Join(h.dir, oldest.ID+".json")); err != nil && !os.IsNotExist(err) {
			return err
		}
		total -= oldest.size
		h.list[end] = Summary{}
		h.list = h.list[:end]
	}
	return nil
}
func (h *History) Save(r *Run) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err = Decode(data); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	final := filepath.Join(h.dir, r.ID+".json")
	if _, err := os.Lstat(final); !os.IsNotExist(err) {
		return errors.New("report already exists")
	}
	f, err := os.CreateTemp(h.dir, ".trial-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.ReadFrom(bytes.NewReader(data)); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), final); err != nil {
		return err
	}
	summary := r.Summary()
	summary.size = len(data)
	h.list = append([]Summary{summary}, h.list...)
	return h.limit()
}
