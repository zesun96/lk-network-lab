package cases

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxCases = 128
const maxFile = 2 << 20
const maxTrials = 200

var idPattern = regexp.MustCompile("^[0-9a-f]{16}$")
var ErrFull = errors.New("case limit reached")
var ErrConflict = errors.New("case changed or already removed")

type Record struct {
	Draft
	ID          string  `json:"id"`
	Fingerprint string  `json:"fingerprint"`
	Created     int64   `json:"created"`
	Trials      []Trial `json:"trials"`
}

type Summary struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Fingerprint string `json:"fingerprint"`
	Created     int64  `json:"created"`
	Tries       int    `json:"tries"`
}

type Store struct {
	dir   string
	mu    sync.RWMutex
	index map[string]Summary
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, index: map[string]Summary{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !e.Type().IsRegular() || !idPattern.MatchString(id) {
			continue
		}
		if len(s.index) >= maxCases {
			return nil, ErrFull
		}
		r, err := s.read(id)
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", id, err)
		}
		changed := false
		for i, t := range r.Trials {
			if t.Verdict == "running" {
				r.Trials[i].Verdict = "failed"
				r.Trials[i].Reason = "interrupted"
				changed = true
			}
		}
		if changed {
			if err = s.save(r); err != nil {
				return nil, err
			}
		}
		s.index[id] = r.summary()
	}
	return s, nil
}

func (r Record) summary() Summary {
	return Summary{r.ID, r.Title, r.Fingerprint, r.Created, len(r.Trials)}
}
func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }
func (s *Store) List() []Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]Summary, 0, len(s.index))
	for _, m := range s.index {
		list = append(list, m)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Created == list[j].Created {
			return list[i].ID < list[j].ID
		}
		return list[i].Created > list[j].Created
	})
	return list
}
func (s *Store) Get(id string) (Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.index[id]; !ok {
		return Record{}, os.ErrNotExist
	}
	return s.read(id)
}
func (s *Store) read(id string) (Record, error) {
	var record Record
	if !idPattern.MatchString(id) {
		return record, os.ErrNotExist
	}
	info, err := os.Lstat(s.path(id))
	if err != nil {
		return record, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return record, errors.New("invalid case file")
	}
	f, err := os.Open(s.path(id))
	if err != nil {
		return record, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, maxFile+1))
	d.DisallowUnknownFields()
	if d.Decode(&record) != nil || d.Decode(new(any)) != io.EOF || record.ID != id || record.Validate() != nil || record.Fingerprint != record.Plan.Fingerprint() || len(record.Trials) > maxTrials {
		return Record{}, errors.New("invalid stored case")
	}
	return record, nil
}
func (s *Store) save(r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxFile {
		return errors.New("case exceeds file limit")
	}
	f, err := os.CreateTemp(s.dir, ".case-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.path(r.ID)); err != nil {
		return err
	}
	s.index[r.ID] = r.summary()
	return nil
}
func (s *Store) Create(d Draft) (Record, error) {
	d.Title = strings.TrimSpace(d.Title)
	if err := d.Validate(); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.index) >= maxCases {
		return Record{}, ErrFull
	}
	var buf [8]byte
	rand.Read(buf[:])
	r := Record{Draft: d, ID: hex.EncodeToString(buf[:]), Fingerprint: d.Plan.Fingerprint(), Created: time.Now().UnixMilli(), Trials: []Trial{}}
	if _, err := os.Lstat(s.path(r.ID)); !os.IsNotExist(err) {
		return Record{}, ErrConflict
	}
	return r, s.save(r)
}

// A single writer updates each attempt in place. After a process restart,
// interrupted attempts remain visible instead of counting as clean runs.
func (s *Store) Record(id string, t Trial) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.index[id]; !ok {
		return os.ErrNotExist
	}
	r, err := s.read(id)
	if err != nil {
		return err
	}
	for i, existing := range r.Trials {
		if existing.Job == t.Job && existing.Attempt == t.Attempt {
			if existing.Verdict != "running" {
				return ErrConflict
			}
			r.Trials[i] = t
			return s.save(r)
		}
	}
	if t.Verdict != "running" {
		return ErrConflict
	}
	r.Trials = append([]Trial{t}, r.Trials...)
	if len(r.Trials) > maxTrials {
		r.Trials = r.Trials[:maxTrials]
	}
	return s.save(r)
}
func (s *Store) Delete(id, fp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.index[id]
	if !ok || m.Fingerprint != fp {
		return ErrConflict
	}
	if err := os.Remove(s.path(id)); err != nil {
		return err
	}
	delete(s.index, id)
	return nil
}
