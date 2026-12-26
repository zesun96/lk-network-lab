package runner

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/livekit/protocol/auth"
	"lk-network-lab/internal/network"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

const testKey = "network-lab"

func nonce() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type action struct {
	Seq    int    `json:"seq"`
	Peer   string `json:"peer"`
	Action string `json:"action"`
}
type pulse struct {
	At      int64          `json:"at"`
	Ready   bool           `json:"ready"`
	Peers   []result.State `json:"peers"`
	After   int            `json:"after"`
	Version string         `json:"version"`
}
type session struct {
	mu                  sync.Mutex
	url, secret, sfuKey string
	clients             []map[string]any
	script              []byte
	rows                []result.Row
	peers               map[string]string
	states              []result.State
	last                map[string]int64
	gaps                map[string]int64
	frames              map[string]int64
	actions             []action
	begin               int64
	stopping            bool
	truncated           bool
	version             string
	ready               chan struct{}
	done                chan struct{}
	failure             chan error
	readyOnce, doneOnce sync.Once
}

func newSession(p scenario.Plan, gates map[string]*network.Gate, relay *network.Relay, script []byte, serverSecret string) (*session, func(), error) {
	s := &session{secret: nonce(), sfuKey: nonce(), script: script, ready: make(chan struct{}), done: make(chan struct{}), failure: make(chan error, 1), peers: map[string]string{}, last: map[string]int64{}, gaps: map[string]int64{}, frames: map[string]int64{}}
	for _, peer := range p.Peers {
		token, err := auth.NewAccessToken(testKey, serverSecret).SetIdentity(peer.ID).SetValidFor(15 * time.Minute).SetVideoGrant(&auth.VideoGrant{RoomJoin: true, Room: "lab-session"}).ToJWT()
		if err != nil {
			return nil, nil, err
		}
		s.clients = append(s.clients, map[string]any{"id": peer.ID, "role": peer.Role, "token": token, "signal": gates[peer.ID].URL(), "ice": relay.ICE(peer.ID)})
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	s.url = "http://" + ln.Addr().String()
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	go srv.Serve(ln)
	return s, func() { srv.Close() }, nil
}

var safeError = regexp.MustCompile(`^(bootstrap|join|first-frame|run|action|drain)( (TypeError|NotAllowedError|ConnectionError|ReferenceError|InvalidStateError|Error))?$`)

func (s *session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if "http://"+r.Host != s.url || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != s.url {
		http.Error(w, "forbidden", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if r.Method == "GET" {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<!doctype html><meta charset=utf-8><style>video,canvas{width:200px}</style><body><script src=/session.js></script>")
			return
		case "/session.js":
			w.Header().Set("Content-Type", "application/javascript")
			w.Write(s.script)
			return
		case "/config":
			if r.Header.Get("X-Lab-Session") == "bootstrap" {
				json.NewEncoder(w).Encode(map[string]any{"clients": s.clients, "secret": s.secret})
				return
			}
		}
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	dec := json.NewDecoder(r.Body)
	if r.URL.Path == "/api/ingest" {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key != s.secret && key != s.sfuKey {
			http.Error(w, "forbidden", 403)
			return
		}
		var rows []result.Row
		if dec.Decode(&rows) != nil || len(rows) > 1000 {
			http.Error(w, "invalid", 400)
			return
		}
		s.mu.Lock()
		for _, x := range rows {
			if x.Origin == "client" && key == s.secret && x.Join != "" {
				s.peers[x.Peer] = x.Join
			}
			if len(s.rows) < 100000 {
				s.rows = append(s.rows, x)
			} else {
				s.truncated = true
			}
		}
		s.mu.Unlock()
		w.Header().Set("X-Observer-Time", fmt.Sprint(time.Now().UnixMilli()))
		w.WriteHeader(204)
		return
	}
	if r.Header.Get("X-Lab-Session") != s.secret {
		http.Error(w, "forbidden", 403)
		return
	}
	switch r.URL.Path {
	case "/pulse":
		var p pulse
		if dec.Decode(&p) != nil || len(p.Peers) != len(s.clients) {
			http.Error(w, "invalid", 400)
			return
		}
		s.mu.Lock()
		s.states = p.Peers
		s.version = p.Version
		for _, c := range p.Peers {
			if c.SID != "" {
				s.peers[c.SID] = c.ID
			}
			if s.begin == 0 || s.stopping {
				continue
			}
			s.last[c.ID] = max(s.last[c.ID], c.LastFrame)
			s.gaps[c.ID] = max(s.gaps[c.ID], c.Gap, p.At-max(s.begin, c.LastFrame))
		}
		if p.Ready {
			s.readyOnce.Do(func() { close(s.ready) })
		}
		todo := append([]action(nil), s.actions[min(len(s.actions), max(0, p.After)):]...)
		stop := s.stopping
		begin := s.begin
		s.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"stop": stop, "actions": todo, "start": begin})
		return
	case "/done":
		s.doneOnce.Do(func() { close(s.done) })
	case "/error":
		var e struct{ Phase string }
		if dec.Decode(&e) != nil || !safeError.MatchString(e.Phase) {
			e.Phase = "unknown"
		}
		select {
		case s.failure <- errors.New("browser failure during " + e.Phase):
		default:
		}
	default:
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(204)
}
func (s *session) start(at int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.begin = at
	for _, c := range s.states {
		s.frames[c.ID] = c.Frames
	}
}
func (s *session) snapshot() []result.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]result.State(nil), s.states...)
	for i := range out {
		out[i].Frames -= s.frames[out[i].ID]
		out[i].SID = ""
	}
	return out
}
func (s *session) apply(e scenario.Change) {
	if e.Action == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = append(s.actions, action{len(s.actions) + 1, e.Peer, e.Action})
}
func (s *session) finish(r *result.Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Truncated = s.truncated
	r.JS = s.version
	for _, row := range s.rows {
		if row.Origin == "client" {
			row.Peer = row.Join
		} else {
			row.Peer = s.peers[row.Peer]
		}
		if row.Peer == "" {
			continue
		}
		row.Join = ""
		r.Rows = append(r.Rows, row)
	}
	r.Compute()
	for _, p := range r.Plan.Peers {
		if p.Role != "publisher" {
			q := r.Quality[p.ID]
			q.MaxFrameGap = max(s.gaps[p.ID], r.End-max(r.Start, s.last[p.ID]))
		}
	}
}
