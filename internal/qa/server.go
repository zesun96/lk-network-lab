package qa

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
	sdk "github.com/livekit/server-sdk-go/v2"
	"golang.org/x/time/rate"

	"lk-network-lab/internal/devicevpn"
	"lk-network-lab/internal/traffic"
)

//go:embed web/*
var web embed.FS

type Config struct {
	Limits                                    Limits
	Listen, OperatorIP, Subnet, State, Bundle string
	OperatorSecret, IngestKey, ReadKey        string
	Collector, Lab                            string
	Target                                    traffic.Target
	MediaPort                                 int
	Pattern                                   traffic.Pattern
	KernelSocket                              string
	DeviceListen, DeviceSFU                   string
	WorkerFile                                string
}
type grant struct {
	user, join, session string
	until               int64
}
type Server struct {
	cfg                Config
	store              *store
	paths              *paths
	service            *sdk.RoomServiceClient
	deviceService      *sdk.RoomServiceClient
	tunnel             *httputil.ReverseProxy
	vpn                *devicevpn.Gateway
	client             *http.Client
	sfu, observer, lab *httputil.ReverseProxy
	ips                *net.IPNet
	mu                 sync.Mutex
	admins             map[string]int64
	grants             map[string]grant
	limits             map[string]*rate.Limiter
	loads              *manager
	ctx                context.Context
}

func private(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("backend must be a fixed local HTTP listener")
	}
	return u, nil
}
func proxy(u *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(u)
		pr.Out.Header.Del("Cookie")
		pr.Out.Header.Del("Forwarded")
		pr.Out.Header.Del("X-Real-IP")
	}, ErrorLog: log.New(io.Discard, "", 0), ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { deny(w, 502, "upstream unavailable") }}
}
func privateRange(block *net.IPNet) bool {
	if block == nil || len(block.IP) != net.IPv4len {
		return false
	}
	last := append(net.IP(nil), block.IP...)
	for i, b := range block.Mask {
		last[i] |= ^b
	}
	return block.IP.IsPrivate() && last.IsPrivate() || block.IP.IsLoopback() && last.IsLoopback()
}
func New(ctx context.Context, c Config) (*Server, error) {
	if c.Limits == (Limits{}) {
		c.Limits = defaultLimits()
	}
	host, _, err := net.SplitHostPort(c.Listen)
	ip := net.ParseIP(host)
	_, ips, e := net.ParseCIDR(c.Subnet)
	if err != nil || e != nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || !privateRange(ips) || !ips.Contains(ip) || !ips.Contains(net.ParseIP(c.OperatorIP)) || c.MediaPort < 1 || c.MediaPort > 65535 {
		return nil, errors.New("QA requires private IPv4 and an explicit operator address in the allowed subnet")
	}
	seen := map[string]bool{}
	for _, v := range []string{c.OperatorSecret, c.IngestKey, c.ReadKey, c.Target.Secret} {
		if len(v) < 32 || seen[v] {
			return nil, errors.New("need distinct QA secrets of at least 32 bytes")
		}
		seen[v] = true
	}
	if c.Target.Key == "" {
		return nil, errors.New("missing test API key")
	}
	sfu, err := private(c.Target.URL)
	if err != nil {
		return nil, err
	}
	obs, err := private(c.Collector)
	if err != nil {
		return nil, err
	}
	lab, err := private(c.Lab)
	if err != nil {
		return nil, err
	}
	db, err := openStore(c.State)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: c, ctx: ctx, store: db, sfu: proxy(sfu), observer: proxy(obs), lab: proxy(lab), ips: ips, admins: map[string]int64{}, grants: map[string]grant{}, limits: map[string]*rate.Limiter{},
		client:  &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		service: c.Target.Service()}
	s.paths = newPaths(ip, c.MediaPort, func(actor, event, target string) { _ = s.store.change(actor, event, target, "", nil) })
	s.paths.book, err = openTrials(c.State)
	if err != nil {
		return nil, err
	}
	s.loads, err = newManager(s)
	if err != nil {
		return nil, err
	}

	if c.DeviceListen != "" {
		u, err := private(c.DeviceSFU)
		if err != nil {
			return nil, err
		}
		if u.String() == sfu.String() {
			return nil, errors.New("require isolated device SFU")
		}
		addr, _, err := net.SplitHostPort(c.DeviceListen)
		if err != nil || addr != host {
			return nil, errors.New("device transport must use the QA address")
		}
		s.tunnel = proxy(u)
		t := c.Target
		t.URL = c.DeviceSFU
		s.deviceService = t.Service()
		s.vpn, err = devicevpn.Start(ctx, filepath.Join(c.State, "vpn"), c.DeviceListen, c.Subnet, s.paths.route, func(id string) bool {
			a, ok := s.store.account(id)
			return ok && a.Mode == "vpn" && a.Session != ""
		})
		if err != nil {
			return nil, err
		}
		s.paths.vpn = s.vpn
	}
	go s.paths.run(ctx)
	return s, nil
}
func reply(w http.ResponseWriter, x any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(x)
}

// Compress only authenticated report data. Login responses, credentials
// and the WebSocket upgrade path never pass through this helper.
func reportJSON(w http.ResponseWriter, r *http.Request, x any) {
	w.Header().Add("Vary", "Accept-Encoding")
	for _, v := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		if strings.TrimSpace(v) == "gzip" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
			defer z.Close()
			_ = json.NewEncoder(z).Encode(x)
			return
		}
	}
	reply(w, x)
}
func deny(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
func parse(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		deny(w, 400, "invalid JSON request")
		return false
	}
	return true
}
func ipOf(r *http.Request) string { ip, _, _ := net.SplitHostPort(r.RemoteAddr); return ip }
func (s *Server) limit(key string, perSecond rate.Limit, burst int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.limits[key]
	if l == nil {
		if len(s.limits) >= 2048 {
			for k, v := range s.limits {
				if v.Tokens() >= float64(v.Burst()) {
					delete(s.limits, k)
				}
			}
		}
		if len(s.limits) >= 2048 {
			return false
		}
		l = rate.NewLimiter(perSecond, burst)
		s.limits[key] = l
	}
	return l.Allow()
}
func cookie(w http.ResponseWriter, key, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "__Host-" + key, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: age})
}
func token(r *http.Request, key string) string {
	if raw := r.Header.Get("Authorization"); strings.HasPrefix(raw, "Bearer ") {
		return strings.TrimPrefix(raw, "Bearer ")
	}
	if c, err := r.Cookie("__Host-" + key); err == nil {
		return c.Value
	}
	return ""
}
func (s *Server) admin(r *http.Request) bool {
	if ipOf(r) != s.cfg.OperatorIP {
		return false
	}
	key := token(r, "qa-admin")
	if key == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp := s.admins[hash(key)]
	return exp > time.Now().Unix()
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Code, Name string
		Admin      bool
	}
	if !parse(w, r, &q) {
		return
	}
	if !s.limit("login/"+ipOf(r), 0.6, 12) {
		deny(w, 429, "slow down")
		return
	}
	if q.Admin {
		if ipOf(r) != s.cfg.OperatorIP || !same(q.Code, s.cfg.OperatorSecret) {
			deny(w, 403, "operator access denied")
			return
		}
		key := random(32)
		s.mu.Lock()
		for k, v := range s.admins {
			if v <= time.Now().Unix() {
				delete(s.admins, k)
			}
		}
		s.admins[hash(key)] = time.Now().Add(8 * time.Hour).Unix()
		s.mu.Unlock()
		cookie(w, "qa-admin", key, 28800)
		reply(w, map[string]bool{"admin": true})
		return
	}
	if len(q.Name) > 64 || strings.ContainsAny(q.Name, "\r\n\x00") || len(q.Code) > 128 {
		deny(w, 400, "invalid label or invitation")
		return
	}
	a, key, err := s.store.login(q.Code, strings.TrimSpace(q.Name))
	if err != nil {
		deny(w, 403, "invitation invalid, expired or in use")
		return
	}
	cookie(w, "qa-session", key, int(a.Expires-time.Now().Unix()))
	reply(w, map[string]any{"seat": a, "session": key})
}
func (s *Server) forSeat(a Seat) *sdk.RoomServiceClient {
	if a.Mode == "vpn" {
		return s.deviceService
	}
	return s.service
}
func (s *Server) join(w http.ResponseWriter, a Seat) {
	if a.Mode == "vpn" {
		if s.vpn == nil {
			deny(w, 503, "device gateway unavailable")
			return
		}
		if _, ok := s.vpn.Lease(a.ID); !ok {
			deny(w, 409, "download and activate the QA device profile first")
			return
		}
	}
	id, ice, err := s.paths.join(a)
	if err != nil {
		deny(w, 409, err.Error())
		return
	}
	pub, sub := a.Role != "subscriber", a.Role != "publisher"
	ttl := min(10*time.Minute, time.Until(time.Unix(a.Expires, 0)))
	jwt, err := auth.NewAccessToken(s.cfg.Target.Key, s.cfg.Target.Secret).SetIdentity(a.ID).SetName(a.Name).SetMetadata(id).SetValidFor(ttl).SetVideoGrant(&auth.VideoGrant{RoomJoin: true, Room: a.Room, CanPublish: &pub, CanSubscribe: &sub}).ToJWT()
	if err != nil {
		deny(w, 500, "could not issue grant")
		s.paths.leave(a.ID, id)
		return
	}
	if err := s.store.change(a.ID, "join", id, a.Room, func(users map[string]account) error {
		u := users[a.ID]
		if !u.active() || !same(u.Session, a.loginHash) {
			return errDenied
		}
		u.Attempts = append(u.Attempts[max(0, len(u.Attempts)-63):], Attempt{Join: id, At: time.Now().UnixMilli()})
		users[a.ID] = u
		return nil
	}); err != nil {
		s.paths.leave(a.ID, id)
		deny(w, 500, "audit unavailable")
		return
	}
	reply(w, map[string]any{"joinId": id, "url": "wss://" + s.cfg.Listen + "/s/" + id, "token": jwt, "ice": ice, "seat": a})
}
func (s *Server) mint(w http.ResponseWriter, r *http.Request, a Seat) {
	var scope Scope
	if !parse(w, r, &scope) {
		return
	}
	if len(scope.Peer) > 64 || len(scope.Room) > 64 || len(scope.Join) > 64 || scope.Peer == "" || scope.Room == "" || scope.Join == "" {
		deny(w, 400, "invalid scope")
		return
	}
	if s.paths.offline(scope.Join) {
		deny(w, 503, "test offline")
		return
	}
	if !s.store.bound(a.ID, scope) {
		if !s.paths.owner(scope.Join, a.ID) {
			deny(w, 403, "unknown session")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		service := s.forSeat(a)
		if service == nil {
			deny(w, 503, "device gateway unavailable")
			return
		}
		who, err := service.GetParticipant(ctx, &livekit.RoomParticipantIdentity{Room: a.Room, Identity: a.ID})
		if err != nil || who.Sid != scope.Peer || who.Metadata != scope.Join {
			deny(w, 403, "participant not bound")
			return
		}
		rooms, err := service.ListRooms(ctx, &livekit.ListRoomsRequest{Names: []string{a.Room}})
		if err != nil || len(rooms.Rooms) != 1 || rooms.Rooms[0].Sid != scope.Room || rooms.Rooms[0].Name != a.Room {
			deny(w, 403, "room not bound")
			return
		}
		if err := s.store.bind(a.ID, scope); err != nil {
			deny(w, 503, "could not retain binding")
			return
		}
	}
	body, _ := json.Marshal(scope)
	req, _ := http.NewRequestWithContext(r.Context(), "POST", s.cfg.Collector+"/api/token", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.cfg.IngestKey)
	resp, err := s.client.Do(req)
	if err != nil {
		deny(w, 503, "collector unavailable")
		return
	}
	defer resp.Body.Close()
	var out struct {
		Token   string `json:"token"`
		Expires int64  `json:"expires"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Token == "" {
		deny(w, 502, "scope refused")
		return
	}
	s.mu.Lock()
	for key, g := range s.grants {
		if g.until <= time.Now().Unix() {
			delete(s.grants, key)
		}
	}
	s.grants[hash(out.Token)] = grant{user: a.ID, join: scope.Join, session: a.loginHash, until: min(a.Expires, out.Expires)}
	s.mu.Unlock()
	reply(w, out)
}
func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	k, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	g := s.grants[hash(k)]
	s.mu.Unlock()
	if g.until <= time.Now().Unix() {
		deny(w, 401, "renew ingest token")
		return
	}
	if u, ok := s.store.account(g.user); !ok || !same(u.Session, g.session) {
		deny(w, 403, "expired account")
		return
	}
	if !s.limit("ingest/"+g.user, 6, 24) {
		deny(w, 429, "rate limited")
		return
	}
	if s.paths.offline(g.join) {
		deny(w, 503, "test offline")
		return
	}
	if r.ContentLength > 2<<20 {
		deny(w, 413, "batch too large")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	s.observer.ServeHTTP(w, r)
}
