package qa

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"

	"lk-network-lab/internal/replay"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/ui"
)

var buildLabel = regexp.MustCompile(`^[a-zA-Z0-9._+-]{0,64}$`)

type Invite struct {
	Build   string `json:"build,omitempty"`
	Room    string `json:"room"`
	Seats   int    `json:"seats"`
	Minutes int    `json:"minutes"`
	Role    string `json:"role"`
	Mode    string `json:"mode"`
}

func (s *Server) invites(w http.ResponseWriter, r *http.Request) {
	var q Invite
	if !parse(w, r, &q) {
		return
	}
	if !buildLabel.MatchString(q.Build) || !strings.HasPrefix(q.Room, "qa-") || !scenario.ValidID(q.Room) || len(q.Room) < 4 ||
		q.Seats < 1 || q.Seats > seatsPerRoom || q.Minutes < 5 || q.Minutes > 1440 ||
		q.Role != "duplex" && q.Role != "publisher" && q.Role != "subscriber" ||
		q.Mode != "direct" && q.Mode != "relay" && q.Mode != "group" && (q.Mode != "vpn" || s.vpn == nil) {
		deny(w, 400, "invalid build label, QA room, role, path or limits")
		return
	}
	runID := "q" + random(7)
	codes := []string{}
	err := s.store.change("operator", "invite", q.Room, q.Mode, func(m map[string]account) error {
		members := 0
		for _, a := range m {
			if a.Room == q.Room && a.active() {
				if (a.Mode == "vpn") != (q.Mode == "vpn") {
					return errInvalid
				}
				members++
			}
		}
		if members+q.Seats > seatsPerRoom || len(m)+q.Seats > 1024 {
			return errFull
		}
		for i := 0; i < q.Seats; i++ {
			code := random(18)
			id := "t" + random(8)
			a := Seat{ID: id, RunID: runID, Build: q.Build, Room: q.Room, Mode: q.Mode, Role: q.Role, Expires: time.Now().Add(time.Duration(q.Minutes) * time.Minute).Unix()}
			m[id] = account{Seat: a, Code: hash(code)}
			codes = append(codes, code)
		}
		return nil
	})
	if err != nil {
		deny(w, 409, "room full, mixed device networks or storage unavailable")
		return
	}
	reply(w, map[string]any{"codes": codes, "runId": runID, "room": q.Room})
}
func (s *Server) leave(w http.ResponseWriter, r *http.Request, a Seat) {
	var q struct {
		Join    string `json:"joinId"`
		Failure string `json:"failure"`
	}
	if !parse(w, r, &q) {
		return
	}
	switch q.Failure {
	case "", "setup", "connect", "publish", "observer":
	default:
		deny(w, 400, "invalid failure stage")
		return
	}
	if !s.paths.owner(q.Join, a.ID) {
		if q.Failure != "" {
			deny(w, 403, "not your session")
			return
		}
		reply(w, true)
		return
	}
	// Release media paths even when the audit store is unavailable.
	defer s.paths.leave(a.ID, q.Join)
	event := "leave"
	if q.Failure != "" {
		event = "join-failed"
	}
	err := s.store.change(a.ID, event, q.Join, q.Failure, func(users map[string]account) error {
		u := users[a.ID]
		if !u.active() || !same(u.Session, a.loginHash) {
			return errDenied
		}
		for i, v := range u.Attempts {
			if v.Join == q.Join && v.End == 0 {
				u.Attempts[i].End = time.Now().UnixMilli()
				u.Attempts[i].Failure = q.Failure
				users[a.ID] = u
				return nil
			}
		}
		return errDenied
	})
	if err != nil {
		deny(w, 503, "could not record session outcome")
		return
	}
	reply(w, true)
}
func (s *Server) disconnect(a Seat) {
	s.mu.Lock()
	for k, g := range s.grants {
		if g.user == a.ID {
			delete(s.grants, k)
		}
	}
	s.mu.Unlock()
	s.paths.leave(a.ID, "")
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	if a.Mode == "vpn" && s.vpn != nil {
		_ = s.vpn.Revoke(a.ID)
	}
	if svc := s.forSeat(a); svc != nil {
		_, _ = svc.RemoveParticipant(ctx, &livekit.RoomParticipantIdentity{Room: a.Room, Identity: a.ID})
	}
}
func (s *Server) changeAccess(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID    string
		Renew bool
	}
	if !parse(w, r, &q) {
		return
	}
	code := ""
	ev := "revoke"
	if q.Renew {
		code = random(18)
		ev = "renew"
	}
	var seat Seat
	err := s.store.change("operator", ev, q.ID, "", func(m map[string]account) error {
		a, ok := m[q.ID]
		if !ok {
			return errDenied
		}
		seat = a.Seat
		a.Session = ""
		a.Code = ""
		a.Revoked = true
		if q.Renew {
			n := 0
			for _, other := range m {
				if other.ID != a.ID && other.Room == a.Room && other.active() {
					if (other.Mode == "vpn") != (a.Mode == "vpn") {
						return errInvalid
					}
					n++
				}
			}
			if n >= seatsPerRoom {
				return errFull
			}
			a.Code = hash(code)
			a.Revoked = false
			a.Expires = time.Now().Add(2 * time.Hour).Unix()
		}
		m[a.ID] = a
		return nil
	})
	if err != nil {
		deny(w, 409, "unknown or unavailable seat")
		return
	}
	s.disconnect(seat)
	reply(w, map[string]string{"code": code})
}
func (s *Server) network(w http.ResponseWriter, r *http.Request, a Seat, admin bool) {
	var q struct {
		Injection
		Repeat  string         `json:"repeat,omitempty"`
		Trace   *replay.Trace  `json:"trace,omitempty"`
		Options replay.Options `json:"options"`
	}
	if !parse(w, r, &q) {
		return
	}
	var plan *scenario.Plan
	if q.Repeat != "" {
		if !admin || q.Trace != nil || q.Join == "" {
			deny(w, 403, "select an existing condition and a target")
			return
		}
		x, err := s.paths.book.get(q.Repeat)
		if err != nil {
			deny(w, 404, "unknown condition")
			return
		}
		if x.Reason == "active" {
			deny(w, 409, "wait for the current condition to finish")
			return
		}
		target := q.Join
		q.Injection = x.Recipe.Injection
		q.Join = target
		plan = x.Recipe.Derived
	}
	if q.Trace != nil {
		if !admin {
			deny(w, 403, "operator required")
			return
		}
		p, err := replay.Derive(*q.Trace, q.Options)
		if err != nil {
			deny(w, 400, err.Error())
			return
		}
		plan = &p
		q.Name = "replay"
	}
	if err := s.paths.inject(q.Injection, a, admin, plan); err != nil {
		if errors.Is(err, errDenied) {
			deny(w, 403, "not allowed")
		} else {
			deny(w, 409, err.Error())
		}
		return
	}
	actor := a.ID
	if admin {
		actor = "operator"
	}
	_ = s.store.change(actor, "network", q.Join, q.Name, nil)
	reply(w, map[string]any{"ok": true, "plan": plan})
}
func (s *Server) signal(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/s/")
	id, path, ok := strings.Cut(rest, "/")
	if !ok || path != "rtc" && path != "rtc/validate" && path != "rtc/v1" && path != "rtc/v1/validate" {
		http.NotFound(w, r)
		return
	}
	if !strings.HasSuffix(path, "/validate") && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		deny(w, 400, "websocket required")
		return
	}
	jwt := r.URL.Query().Get("access_token")
	if ah := r.Header.Get("Authorization"); ah != "" {
		jwt, ok = strings.CutPrefix(ah, "Bearer ")
		if !ok {
			deny(w, 401, "invalid session")
			return
		}
	}
	v, err := auth.ParseAPIToken(jwt)
	if err != nil || v.APIKey() != s.cfg.Target.Key {
		deny(w, 401, "invalid session")
		return
	}
	_, g, err := v.Verify(s.cfg.Target.Secret)
	if err != nil || g == nil || g.Video == nil || !g.Video.RoomJoin || g.Metadata != id || !s.paths.owner(id, g.Identity) {
		deny(w, 403, "different session")
		return
	}
	ctx, done, ok := s.paths.openSignal(r.Context(), id)
	if !ok {
		deny(w, 503, "unavailable")
		return
	}
	defer done()
	r = r.WithContext(ctx)
	r.URL.Path = "/" + path
	r.URL.RawPath = ""
	a, ok := s.store.account(g.Identity)
	if !ok || a.Session == "" || a.Room != g.Video.Room {
		deny(w, 403, "expired session")
		return
	}
	if a.Mode == "vpn" {
		if s.tunnel == nil {
			deny(w, 503, "device gateway unavailable")
			return
		}
		s.tunnel.ServeHTTP(w, r)
		return
	}
	s.sfu.ServeHTTP(w, r)
}
func (s *Server) operator(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "POST /qa/invite":
		s.invites(w, r)
	case "POST /qa/access":
		s.changeAccess(w, r)
	case "POST /qa/control":
		s.network(w, r, Seat{}, true)
	case "GET /qa/overview":
		seats, events := s.store.list()
		reportJSON(w, r, map[string]any{"seats": seats, "events": events, "trials": s.paths.book.list(), "calls": s.paths.list(""), "jobs": s.loads.list(), "kernel": s.cfg.KernelSocket != "", "deviceNetwork": s.vpn != nil})
	case "GET /qa/run":
		id := r.URL.Query().Get("id")
		seats, events := s.store.list()
		members := map[string]bool{}
		var roster []Info
		for _, seat := range seats {
			if id != "" && seat.RunID == id {
				members[seat.ID] = true
				roster = append(roster, seat)
			}
		}
		if len(roster) == 0 {
			deny(w, 404, "missing QA run")
			return
		}
		var markers []Audit
		for _, e := range events {
			if members[e.Actor] && e.Event == "incident" {
				markers = append(markers, e)
			}
		}
		var trials []trialSummary
		for _, t := range s.paths.book.list() {
			if members[t.User] {
				trials = append(trials, t)
			}
		}
		reportJSON(w, r, map[string]any{"runId": id, "seats": roster, "incidents": markers, "trials": trials})
	case "GET /qa/trial":
		x, err := s.paths.book.get(r.URL.Query().Get("id"))
		if err != nil {
			deny(w, 404, "missing condition")
			return
		}
		reportJSON(w, r, x)
	case "POST /qa/task":
		s.loads.handle(w, r)
	case "POST /qa/cancel":
		s.loads.cancelJob(w, r)
	case "GET /qa/job":
		s.loads.details(w, r)
	case "GET /observer/", "GET /api/report", "GET /api/replay":
		if r.URL.Path == "/observer/" {
			r.URL.Path = "/"
			r.URL.RawPath = ""
		}
		r.Header.Set("Authorization", "Bearer "+s.cfg.ReadKey)
		s.observer.ServeHTTP(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/assets/") && r.Method == "GET" && safePath(r.URL.Path) {
			r.Header.Del("Authorization")
			s.observer.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/lab/") && safePath(r.URL.Path) {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, "/lab")
			r.URL.RawPath = ""
			r.Header.Del("Authorization")
			r.Header.Del("Origin")
			s.lab.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}
}
func safePath(p string) bool {
	return !strings.Contains(p, "..") && !strings.ContainsAny(p, "\\\x00") && !strings.Contains(p, "//")
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "microphone=(self), camera=(self)")
	ip := ipOf(r)
	if !s.ips.Contains(net.ParseIP(ip)) || r.Host != s.cfg.Listen || r.TLS == nil || !safePath(r.URL.Path) {
		deny(w, 403, "private HTTPS endpoint")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+s.cfg.Listen {
		deny(w, 403, "origin denied")
		return
	}
	if r.Method == "POST" && (!strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.Header.Get("Sec-Fetch-Site") == "cross-site") {
		deny(w, 403, "JSON from the QA origin is required")
		return
	}
	if !s.limit("request/"+ip, 80, 180) {
		deny(w, 429, "rate limited")
		return
	}
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/s/") {
		s.signal(w, r)
		return
	}
	op := s.admin(r)
	a, tester := s.store.lookup(token(r, "qa-session"))
	route := r.Method + " " + r.URL.Path
	switch route {
	case "GET /ui/language.js", "GET /ui/portal.js":
		ui.ServeJS(w, r)
		return
	case "GET /", "GET /admin", "GET /qa.css", "GET /operator.js":
		file := r.URL.Path[1:]
		if file == "admin" && ip != s.cfg.OperatorIP {
			deny(w, 403, "operator workstation required")
			return
		}
		switch file {
		case "", "admin":
			if file == "admin" {
				file = "admin.html"
			} else {
				file = "index.html"
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		case "qa.css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		case "operator.js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		data, err := web.ReadFile("web/" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' wss://"+s.cfg.Listen+"; media-src 'self' blob:; img-src 'self' data:; worker-src 'self' blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Write(data)
		return
	case "GET /qa.js":
		w.Header().Set("Vary", "Accept-Encoding")
		for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
			if strings.TrimSpace(part) == "gzip" {
				if _, err := os.Stat(s.cfg.Bundle + ".gz"); err == nil {
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					w.Header().Set("Content-Encoding", "gzip")
					http.ServeFile(w, r, s.cfg.Bundle+".gz")
					return
				}
			}
		}
		http.ServeFile(w, r, s.cfg.Bundle)
		return
	case "GET /healthz":
		reply(w, map[string]bool{"qa": true, "admin": op, "operator": ip == s.cfg.OperatorIP, "lab": op, "auth": !op})
		return
	case "POST /qa/login":
		s.login(w, r)
		return
	case "POST /qa/logout":
		if op {
			s.mu.Lock()
			delete(s.admins, hash(token(r, "qa-admin")))
			s.mu.Unlock()
		}
		if tester {
			if err := s.store.change(a.ID, "logout", "", "", func(m map[string]account) error {
				u := m[a.ID]
				if !same(a.loginHash, u.Session) {
					return errDenied
				}
				u.Session = ""
				m[a.ID] = u
				return nil
			}); err != nil {
				deny(w, 503, "could not revoke session")
				return
			}
			s.disconnect(a)
		}
		cookie(w, "qa-session", "", -1)
		cookie(w, "qa-admin", "", -1)
		reply(w, true)
		return
	case "POST /api/ingest":
		s.ingest(w, r)
		return
	}
	switch route {
	case "GET /qa/me", "POST /qa/device", "POST /qa/join", "POST /qa/leave", "POST /qa/token", "POST /qa/profile", "POST /qa/mark":
		if !tester {
			deny(w, 401, "tester sign in required")
			return
		}
		if r.Method == "POST" && !s.limit("tester/"+a.ID, 5, 20) {
			deny(w, 429, "retry later")
			return
		}
		switch r.URL.Path {
		case "/qa/me":
			reply(w, map[string]any{"seat": a, "calls": s.paths.list(a.ID)})
		case "/qa/device":
			if a.Mode != "vpn" || s.vpn == nil {
				deny(w, 403, "device access not enabled")
				return
			}
			if len(s.paths.list(a.ID)) != 0 {
				deny(w, 409, "leave before replacing device credentials")
				return
			}
			if !s.limit("device/"+a.ID, 0.1, 2) {
				deny(w, 429, "retry later")
				return
			}
			if err := s.store.change(a.ID, "device", a.Room, "", nil); err != nil {
				deny(w, 503, "audit unavailable")
				return
			}
			profile, err := s.vpn.Provision(a.ID, a.Expires)
			if err != nil {
				deny(w, 503, "device provision failed")
				return
			}
			w.Header().Set("Content-Disposition", "attachment; filename=lkqa.conf")
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte(profile))
		case "/qa/join":
			s.join(w, a)
		case "/qa/leave":
			s.leave(w, r, a)
		case "/qa/token":
			s.mint(w, r, a)
		case "/qa/profile":
			s.network(w, r, a, false)
		case "/qa/mark":
			var q struct {
				Join string `json:"joinId"`
			}
			if !parse(w, r, &q) {
				return
			}
			if !s.paths.owner(q.Join, a.ID) {
				deny(w, 403, "not your session")
				return
			}
			if err := s.store.change(a.ID, "incident", q.Join, a.Room, nil); err != nil {
				deny(w, 503, "audit unavailable")
				return
			}
			reply(w, true)
		}
	default:
		if !op {
			deny(w, 403, "operator required")
			return
		}
		s.operator(w, r)
	}
}
