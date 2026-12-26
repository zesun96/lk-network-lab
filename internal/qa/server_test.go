package qa

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/traffic"
)

const op = "10.2.0.3"
const client = "10.2.0.4"

func portal(t *testing.T) *Server {
	t.Helper()
	c := Config{Listen: "10.2.0.2:9443", OperatorIP: op, Subnet: "10.2.0.0/24", State: t.TempDir(), OperatorSecret: random(32), IngestKey: random(32), ReadKey: random(32), Target: traffic.Target{URL: "http://127.0.0.1:1", Key: "QA", Secret: random(32)}, Lab: "http://127.0.0.1:2", Collector: "http://127.0.0.1:3", MediaPort: 17882}
	s, err := New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func req(t *testing.T, s *Server, ip, key, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	method := "GET"
	var d io.Reader
	if body != nil {
		method = "POST"
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		d = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, "https://"+s.cfg.Listen+path, d)
	r.RemoteAddr = ip + ":55000"
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s returned %d, want %d", path, w.Code, status)
	}
	return w
}
func body[T any](t *testing.T, w *httptest.ResponseRecorder) (v T) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return
}

func operator(t *testing.T, s *Server) string {
	t.Helper()
	w := req(t, s, op, "", "/qa/login", map[string]any{"admin": true, "code": s.cfg.OperatorSecret}, 200)
	c := w.Result().Cookies()[0]
	if c.Name != "__Host-qa-admin" || !c.HttpOnly || !c.Secure || c.Path != "/" || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session cookie")
	}
	return c.Value
}
func invitation(t *testing.T, s *Server, k string) string {
	t.Helper()
	w := req(t, s, op, k, "/qa/invite", Invite{Room: "qa-a", Role: "duplex", Mode: "direct", Seats: 1, Minutes: 20}, 200)
	return body[struct{ Codes []string }](t, w).Codes[0]
}

func TestPortalBoundary(t *testing.T) {
	s := portal(t)
	a := operator(t, s)
	for _, p := range []string{"/qa/overview", "/api/report", "/api/replay", "/lab/", "/observer/", "/assets/app.js"} {
		req(t, s, op, "", p, nil, 403)
		req(t, s, client, a, p, nil, 403)
	}
	req(t, s, op, a, "/api/webhook", map[string]any{}, 404)
	req(t, s, op, a, "/lab/../api/report", nil, 403)
	req(t, s, client, "", "/admin", nil, 403)
	req(t, s, "10.2.1.1", "", "/healthz", nil, 403)
	req(t, s, op, "", "/qa/login", map[string]any{"admin": true, "code": s.cfg.ReadKey}, 403)
	for _, u := range []string{"https://example.org", "http://192.168.0.1:1234", "http://127.0.0.1:1/x", "http://test@127.0.0.1:1"} {
		if _, err := private(u); err == nil {
			t.Error("unsafe backend", u)
		}
	}
	for _, k := range []string{"plain", "origin", "host", "cross"} {
		r := httptest.NewRequest("GET", "https://"+s.cfg.Listen+"/healthz", nil)
		r.RemoteAddr = op + ":321"
		switch k {
		case "plain":
			r.TLS = nil
		case "origin":
			r.Header.Set("Origin", "https://example.org")
		case "host":
			r.Host = "example.org"
		case "cross":
			r.Method = "POST"
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Error("accepted", k)
		}
	}
}

func TestInvitesBindingAndRevocation(t *testing.T) {
	s := portal(t)
	admin := operator(t, s)
	code := invitation(t, s, admin)
	login := map[string]string{"name": "Test", "code": code}
	x := body[struct {
		Session string
		Seat    Seat
	}](t, req(t, s, client, "", "/qa/login", login, 200))
	req(t, s, client, "", "/qa/login", login, 403)
	if x.Session == "" || x.Seat.ID == "" {
		t.Fatal("missing seat")
	}
	req(t, s, client, x.Session, "/qa/me", nil, 200)
	req(t, s, client, x.Session, "/qa/overview", nil, 403)
	req(t, s, client, x.Session, "/qa/token", Scope{"other", "other", "other"}, 403)
	type ticket struct{ JoinID, Token, URL string }
	first := body[ticket](t, req(t, s, client, x.Session, "/qa/join", struct{}{}, 200))
	if !s.paths.owner(first.JoinID, x.Seat.ID) {
		t.Fatal("unbound call")
	}
	fake := "/s/" + first.JoinID + "/rtc/validate"
	req(t, s, client, "", fake, nil, 401)
	second := body[ticket](t, req(t, s, client, x.Session, "/qa/join", struct{}{}, 200))
	if s.paths.owner(first.JoinID, x.Seat.ID) || first.JoinID == second.JoinID {
		t.Fatal("call did not rotate")
	}
	req(t, s, client, second.Token, fake, nil, 403)
	req(t, s, client, first.Token, "/s/"+second.JoinID+"/rtc/validate", nil, 403)
	req(t, s, client, x.Session, "/qa/profile", Injection{Join: second.JoinID, Seconds: 5, Name: "media"}, 409)
	req(t, s, client, x.Session, "/qa/profile", Injection{Join: first.JoinID, Name: "clean"}, 403)
	scope := Scope{"RM_1", "PA_2", first.JoinID}
	if err := s.store.bind(x.Seat.ID, scope); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(s.cfg.State)
	if err != nil {
		t.Fatal(err)
	}
	if !db.bound(x.Seat.ID, scope) || db.bound(x.Seat.ID, Scope{"RM_1", "PA_2", second.JoinID}) {
		t.Fatal("scope not retained correctly")
	}
	b, _ := os.ReadFile(filepath.Join(s.cfg.State, "accounts.json"))
	for _, secret := range []string{code, x.Session, admin, first.Token, second.Token, s.cfg.Target.Secret} {
		if secret == "" || bytes.Contains(b, []byte(secret)) {
			t.Fatal("secret persisted")
		}
	}
	user := x.Seat.ID
	s.mu.Lock()
	s.grants[hash("old")] = grant{user: user, join: first.JoinID, session: hash(x.Session), until: time.Now().Unix() + 900}
	s.mu.Unlock()
	req(t, s, op, admin, "/qa/access", map[string]any{"id": user, "renew": false}, 200)
	req(t, s, client, x.Session, "/qa/me", nil, 401)
	req(t, s, client, "old", "/api/ingest", []any{}, 401)
	if s.paths.owner(second.JoinID, user) {
		t.Fatal("revoked path retained")
	}
}

func TestTesterLogoutEndsIngestGrant(t *testing.T) {
	s := portal(t)
	code := invitation(t, s, operator(t, s))
	who := body[struct {
		Session string
		Seat    Seat
	}](t, req(t, s, client, "", "/qa/login", map[string]string{"name": "Tester", "code": code}, 200))
	s.mu.Lock()
	s.grants[hash("preLogout")] = grant{user: who.Seat.ID, session: hash(who.Session), until: time.Now().Unix() + 900}
	s.mu.Unlock()
	req(t, s, client, who.Session, "/qa/logout", struct{}{}, 200)
	req(t, s, client, "preLogout", "/api/ingest", []any{}, 401)
	req(t, s, client, who.Session, "/qa/me", nil, 401)
	// Even a grant that finished minting after logout belongs to the old session.
	s.mu.Lock()
	s.grants[hash("late")] = grant{user: who.Seat.ID, session: hash(who.Session), until: time.Now().Unix() + 900}
	s.mu.Unlock()
	req(t, s, client, "late", "/api/ingest", []any{}, 403)
}
func TestManagementRangeAndGzip(t *testing.T) {
	for cidr, allow := range map[string]bool{"0.0.0.0/0": false, "10.0.0.0/7": false, "127.0.0.0/8": true, "172.16.0.0/12": true, "192.168.3.0/24": true, "::/0": false} {
		_, ips, _ := net.ParseCIDR(cidr)
		if privateRange(ips) != allow {
			t.Fatal(cidr)
		}
	}
	s := portal(t)
	r := httptest.NewRequest("GET", "https://"+s.cfg.Listen+"/qa/overview", nil)
	r.RemoteAddr = op + ":55000"
	r.Header.Set("Authorization", "Bearer "+operator(t, s))
	r.Header.Set("Accept-Encoding", "br, gzip")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	gz, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	b, err := io.ReadAll(gz)
	if err != nil || !json.Valid(b) || bytes.Contains(b, []byte(s.cfg.OperatorSecret)) {
		t.Fatal("bad compressed overview")
	}
}
func TestRedeemOnceAndTransactionRollback(t *testing.T) {
	s := portal(t)
	code := invitation(t, s, operator(t, s))
	var mu sync.Mutex
	succeeded := 0
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, _, err := s.store.login(code, "demo"); err == nil {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if succeeded != 1 {
		t.Fatal(succeeded)
	}
	before, _ := s.store.list()
	err := s.store.change("test", "test", "", "", func(m map[string]account) error { clear(m); return errDenied })
	after, _ := s.store.list()
	if err == nil || len(before) != len(after) {
		t.Fatal("transaction leaked")
	}
}
func TestPreflightAndAdmission(t *testing.T) {
	s := portal(t)
	k := operator(t, s)
	q := task{Kind: "preflight", Kernel: &kernel.Request{Scenario: scenario.Presets()[5]}}
	want := body[kernel.Tree](t, req(t, s, op, k, "/qa/task", q, 200))
	if want.Bridges != 6 || want.Pairs != 14 || want.Namespaces != 15 {
		t.Fatal(want)
	}
	q.Kind = "kernel"
	req(t, s, op, k, "/qa/task", q, 503)
	q.Kernel.Scenario.Peers[0].ID = "bad;command"
	req(t, s, op, k, "/qa/task", q, 400)
	req(t, s, op, k, "/qa/task", map[string]any{"kind": "load", "url": "https://untrusted.invalid"}, 400)
	req(t, s, op, k, "/qa/task", task{Kind: "load", Load: traffic.Plan{Rooms: 1, Peers: 2, Publishers: 1, Subscriptions: 1, Rate: 1, Seconds: 5, Room: "qa-no-seat"}}, 400)
	if strings.Contains(string(req(t, s, op, k, "/qa/overview", nil, 200).Body.Bytes()), s.cfg.OperatorSecret) {
		t.Fatal("credential in response")
	}
}
