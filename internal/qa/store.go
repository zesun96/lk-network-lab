// Package qa manages test identities, LiveKit grants and controlled media paths.
package qa

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

func random(n int) string   { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func hash(s string) string  { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func same(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

var (
	errFull    = errors.New("QA room or account limit reached")
	errDenied  = errors.New("access denied or expired")
	errInvalid = errors.New("invalid request")
)

type Seat struct {
	loginHash string
	ID        string `json:"id"`
	RunID     string `json:"runId,omitempty"`
	Build     string `json:"build,omitempty"`
	Room      string `json:"room"`
	Role      string `json:"role"`
	Mode      string `json:"mode"`
	Name      string `json:"name"`
	Expires   int64  `json:"expires"`
	Revoked   bool   `json:"revoked,omitempty"`
}
type Scope struct {
	Room string `json:"room"`
	Peer string `json:"peer"`
	Join string `json:"joinId"`
}
type Binding struct {
	Scope
	At int64 `json:"at"`
}

// Attempts exist before an SFU can assign room and participant SIDs.
// A missing end means no authenticated leave receipt arrived.
type Attempt struct {
	Join    string `json:"joinId"`
	At      int64  `json:"at"`
	End     int64  `json:"end,omitempty"`
	Failure string `json:"failure,omitempty"`
}
type account struct {
	Seat
	Code     string    `json:"inviteHash,omitempty"`
	Session  string    `json:"sessionHash,omitempty"`
	Bindings []Binding `json:"bindings,omitempty"`
	Attempts []Attempt `json:"attempts,omitempty"`
}
type Audit struct {
	At     int64  `json:"at"`
	Actor  string `json:"actor"`
	Event  string `json:"event"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}
type database struct {
	Accounts map[string]account
	Events   []Audit
}
type store struct {
	mu   sync.Mutex
	path string
	data database
}

func openStore(dir string) (*store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &store{path: filepath.Join(dir, "accounts.json"), data: database{Accounts: map[string]account{}}}
	b, err := os.ReadFile(s.path)
	if err == nil {
		err = json.Unmarshal(b, &s.data)
		if s.data.Accounts == nil {
			return nil, errors.New("invalid accounts file")
		}
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}
func writeJSON(path string, obj any) error {
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".qa-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (s *store) change(actor, event, target, detail string, edit func(map[string]account) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	next := database{Accounts: make(map[string]account, len(s.data.Accounts)+1)}
	for id, a := range s.data.Accounts {
		if a.Expires < now-7*86400 {
			continue
		}
		a.Bindings = slices.DeleteFunc(slices.Clone(a.Bindings), func(b Binding) bool { return b.At < now-7*86400 })
		a.Attempts = slices.DeleteFunc(slices.Clone(a.Attempts), func(v Attempt) bool { return v.At < (now-7*86400)*1000 })
		next.Accounts[id] = a
	}
	if edit != nil {
		if err := edit(next.Accounts); err != nil {
			return err
		}
	}
	next.Events = append(slices.Clone(s.data.Events[max(0, len(s.data.Events)-999):]), Audit{time.Now().UnixMilli(), actor, event, target, detail})
	if err := writeJSON(s.path, &next); err != nil {
		return err
	}
	s.data = next
	return nil
}
func (a Seat) active() bool { return !a.Revoked && time.Now().Unix() < a.Expires }
func (s *store) login(code, label string) (Seat, string, error) {
	var seat Seat
	token := random(32)
	err := s.change("tester", "redeemed", "", "", func(accounts map[string]account) error {
		for id, a := range accounts {
			if !a.active() || !same(a.Code, hash(code)) {
				continue
			}
			a.Code = ""
			a.Session = hash(token)
			a.Name = label
			accounts[id] = a
			seat = a.Seat
			return nil
		}
		return errDenied
	})
	if err != nil {
		return Seat{}, "", err
	}
	return seat, token, nil
}
func (s *store) lookup(token string) (Seat, bool) {
	if token == "" {
		return Seat{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := hash(token)
	for _, a := range s.data.Accounts {
		if same(key, a.Session) && a.active() {
			seat := a.Seat
			seat.loginHash = key
			return seat, true
		}
	}
	return Seat{}, false
}
func (s *store) account(id string) (account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Accounts[id]
	return a, ok && a.active()
}
func (s *store) bound(id string, scope Scope) bool {
	a, ok := s.account(id)
	if !ok {
		return false
	}
	for _, b := range a.Bindings {
		if b.Scope == scope && b.At >= time.Now().Unix()-7*86400 {
			return true
		}
	}
	return false
}
func (s *store) bind(id string, scope Scope) error {
	return s.change(id, "bound", scope.Join, scope.Peer, func(m map[string]account) error {
		a, ok := m[id]
		if !ok || !a.active() {
			return errDenied
		}
		for _, b := range a.Bindings {
			if b.Scope == scope {
				return nil
			}
		}
		a.Bindings = append(a.Bindings, Binding{scope, time.Now().Unix()})
		if len(a.Bindings) > 512 {
			return errFull
		}
		m[id] = a
		return nil
	})
}

type Info struct {
	Seat
	Attempts []Attempt `json:"attempts,omitempty"`
	Redeemed bool      `json:"redeemed"`
	Bindings []Binding `json:"bindings,omitempty"`
}

func (s *store) list() ([]Info, []Audit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []Info{}
	for _, a := range s.data.Accounts {
		list = append(list, Info{Seat: a.Seat, Redeemed: a.Session != "", Bindings: a.Bindings, Attempts: a.Attempts})
	}
	slices.SortFunc(list, func(a, b Info) int { return int(b.Expires - a.Expires) })
	return list, slices.Clone(s.data.Events)
}
