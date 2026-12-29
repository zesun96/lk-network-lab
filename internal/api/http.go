package api

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"

	"lk-network-lab/internal/replay"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/ui"
)

//go:embed web/*
var web embed.FS

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	send(w, status, map[string]string{"error": msg})
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid or oversized JSON request, or unsupported field")
		return false
	}
	return true
}

func (j *Jobs) Handler(local, public string) http.Handler {
	mux := http.NewServeMux()
	j.scenarioRoutes(mux)
	j.caseRoutes(mux)
	physicalRoutes(mux, j.physical)
	mux.HandleFunc("GET /ui/language.js", ui.ServeJS)
	mux.HandleFunc("GET /ui/lab.js", ui.ServeJS)
	assets, _ := fs.Sub(web, "web")
	files := http.FileServerFS(assets)
	mux.Handle("GET /", files)
	if j.virtual != nil {
		child := http.NewServeMux()
		virtualRoutes(child, j.virtual)
		// Share static assets and the scenario library. A PVE route cannot
		// fall through to the physical controller or mutate the library.
		for _, path := range []string{"GET /ui/", "GET /api/catalog", "GET /api/scenarios", "GET /api/scenarios/{id}", "POST /api/derive", "POST /api/validate"} {
			child.Handle(path, mux)
		}
		child.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "physical.html")
			w.WriteHeader(http.StatusFound)
		})
		child.Handle("GET /", files)
		handler := http.StripPrefix("/pve", child)
		mux.Handle("GET /pve/", handler)
		mux.Handle("POST /pve/", handler)
	}
	mux.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, r *http.Request) {
		var builds []map[string]string
		for _, b := range j.builds {
			builds = append(builds, map[string]string{"name": b.Name, "revision": b.Revision})
		}
		send(w, 200, map[string]any{"cases": j.cases != nil, "pve": j.virtual != nil, "presets": scenario.Presets(), "builds": builds, "blank": scenario.Base("新场景", 30000)})
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		job := j.status()
		send(w, 200, map[string]any{"job": job, "history": j.history.List()})
	})
	mux.HandleFunc("GET /api/active/{id}", func(w http.ResponseWriter, r *http.Request) {
		j.mu.Lock()
		plan := j.activePlan
		id := j.job.ID
		j.mu.Unlock()
		if plan == nil || r.PathValue("id") != id {
			fail(w, 404, "no such active experiment")
			return
		}
		send(w, 200, plan)
	})
	mux.HandleFunc("GET /api/runs/{id}/trace/{peer}", func(w http.ResponseWriter, r *http.Request) {
		data, err := j.history.Read(r.PathValue("id"))
		if err != nil {
			fail(w, 404, "report not found")
			return
		}
		run, err := result.Decode(data)
		if err != nil {
			fail(w, 500, "invalid report")
			return
		}
		t, err := replay.FromRun(run, r.PathValue("peer"))
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		if len(t.Rows) == 0 || len(t.Rows) > 12000 {
			fail(w, 400, "no samples or trace too large")
			return
		}
		send(w, 200, t)
	})
	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		data, err := j.history.Read(r.PathValue("id"))
		if errors.Is(err, os.ErrNotExist) {
			fail(w, 404, "report not found")
			return
		}
		if err != nil {
			fail(w, 500, "could not read report")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	mux.HandleFunc("POST /api/compare", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			IDs []string `json:"ids"`
		}
		if !read(w, r, &q) {
			return
		}
		if len(q.IDs) > result.MaxHistory {
			fail(w, 400, "select fewer runs")
			return
		}
		index := map[string]result.Summary{}
		for _, s := range j.history.List() {
			index[s.ID] = s
		}
		list := make([]result.Summary, 0, len(q.IDs))
		for _, id := range q.IDs {
			s, ok := index[id]
			if !ok {
				fail(w, 404, "report not found")
				return
			}
			list = append(list, s)
		}
		groups, err := result.Compare(list)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, groups)
	})
	mux.HandleFunc("POST /api/derive-group", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Trace      replay.Group   `json:"trace"`
			Options    replay.Options `json:"options"`
			SharedKbps int            `json:"sharedKbps"`
		}
		if !read(w, r, &q) {
			return
		}
		plan, err := replay.DeriveGroup(q.Trace, q.Options, q.SharedKbps)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, plan)
	})
	mux.HandleFunc("POST /api/derive", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Trace   replay.Trace   `json:"trace"`
			Options replay.Options `json:"options"`
		}
		if !read(w, r, &q) {
			return
		}
		p, err := replay.Derive(q.Trace, q.Options)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, p)
	})
	mux.HandleFunc("POST /api/validate", func(w http.ResponseWriter, r *http.Request) {
		var p scenario.Plan
		if !read(w, r, &p) {
			return
		}
		if err := p.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, p)
	})
	mux.HandleFunc("POST /api/run", func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if !read(w, r, &req) {
			return
		}
		job, err := j.Start(req)
		if errors.Is(err, ErrBusy) {
			fail(w, 409, err.Error())
			return
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 202, job)
	})
	mux.HandleFunc("POST /api/cancel", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !read(w, r, &req) {
			return
		}
		if !j.Cancel(req.ID) {
			fail(w, 409, "that experiment is no longer active")
			return
		}
		send(w, 202, j.status())
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
		if r.Host == "" || r.Host != local && r.Host != public || origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host || site == "cross-site" && r.Method != "GET" {
			fail(w, 403, "invalid host or origin")
			return
		}
		if r.Method == "POST" {
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "application/json" || r.Header.Get("X-Lab") != "1" {
				fail(w, 403, "expected JSON from the lab client")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}
