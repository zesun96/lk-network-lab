// Package library stores editable scenarios separately from immutable run reports.
package library

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"lk-network-lab/internal/scenario"
)

const (
	maxEntries = 256
	maxFile    = 8 << 20
	maxBytes   = 256 << 20
)

var (
	validID      = regexp.MustCompile(`^[a-f0-9]{16}$`)
	ErrMissing   = errors.New("saved scenario not found")
	ErrChanged   = errors.New("saved scenario has changed")
	ErrDuplicate = errors.New("scenario name is already in use")
	ErrFull      = errors.New("scenario library is full")
	ErrInvalid   = errors.New("invalid scenario")
)

type Record struct {
	ID       string        `json:"id"`
	Revision string        `json:"revision"`
	Updated  int64         `json:"updated"`
	Plan     scenario.Plan `json:"scenario"`
}

type Summary struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Updated  int64  `json:"updated"`
	Name     string `json:"name"`
	Duration int    `json:"durationMs"`
	size     int
}

// Store has one writer per lab service. Only metadata stays resident.
type Store struct {
	mu    sync.RWMutex
	dir   string
	index map[string]Summary
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, index: make(map[string]Summary)}
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !validID.MatchString(id) || !f.Type().IsRegular() {
			continue
		}
		r, size, err := s.read(id)
		if err != nil {
			// Leave damaged files alone and keep other lab functions available.
			log.Printf("skipping unreadable scenario %s", id)
			continue
		}
		s.index[id] = r.summary(size)
	}
	return s, nil
}

func (r Record) summary(size int) Summary {
	return Summary{ID: r.ID, Revision: r.Revision, Updated: r.Updated, Name: r.Plan.Name, Duration: r.Plan.Duration, size: size}
}

func (s *Store) List() []Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Summary, 0, len(s.index))
	for _, item := range s.index {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Updated == out[j].Updated {
			return out[i].ID < out[j].ID
		}
		return out[i].Updated > out[j].Updated
	})
	return out
}

func (s *Store) Get(id string) (Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.index[id]; !ok {
		return Record{}, ErrMissing
	}
	r, _, err := s.read(id)
	return r, err
}

func (s *Store) read(id string) (Record, int, error) {
	var r Record
	f, err := os.Open(filepath.Join(s.dir, id+".json"))
	if err != nil {
		return r, 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return r, 0, err
	}
	if len(data) > maxFile || json.Unmarshal(data, &r) != nil || r.ID != id || !validID.MatchString(r.Revision) || r.Updated < 1 || r.Plan.Validate() != nil {
		return Record{}, 0, ErrInvalid
	}
	return r, len(data), nil
}

func token() string {
	var buf [8]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func (s *Store) check(id, revision string) error {
	item, ok := s.index[id]
	if !ok {
		return ErrMissing
	}
	if item.Revision != revision {
		return ErrChanged
	}
	return nil
}

// Save creates an independent copy when both id and revision are empty.
// A replacement must name exactly the revision opened by the editor.
func (s *Store) Save(id, revision string, plan scenario.Plan) (Record, error) {
	plan.Name = strings.TrimSpace(plan.Name)
	if err := plan.Validate(); err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if plan.Timeline == nil {
		plan.Timeline = []scenario.Change{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		if revision != "" {
			return Record{}, ErrChanged
		}
		if len(s.index) >= maxEntries {
			return Record{}, ErrFull
		}
		id = token()
		if _, err := os.Lstat(filepath.Join(s.dir, id+".json")); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return Record{}, err
			}
			return Record{}, ErrChanged
		}
	} else if err := s.check(id, revision); err != nil {
		return Record{}, err
	}
	used := 0
	for k, item := range s.index {
		if k == id {
			continue
		}
		if strings.EqualFold(item.Name, plan.Name) {
			return Record{}, ErrDuplicate
		}
		used += item.size
	}
	r := Record{ID: id, Revision: token(), Updated: time.Now().UnixMilli(), Plan: plan}
	data, err := json.Marshal(r)
	if err != nil {
		return Record{}, err
	}
	if len(data) > maxFile || used+len(data) > maxBytes {
		return Record{}, ErrFull
	}
	f, err := os.CreateTemp(s.dir, ".scenario-*")
	if err != nil {
		return Record{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return Record{}, err
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir, id+".json")); err != nil {
		return Record{}, err
	}
	s.index[id] = r.summary(len(data))
	return r, nil
}

func (s *Store) Delete(id, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(id, revision); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.dir, id+".json")); err != nil {
		return err
	}
	delete(s.index, id)
	return nil
}
