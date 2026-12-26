package qa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/traffic"
)

type task struct {
	Kind   string          `json:"kind"`
	Load   traffic.Plan    `json:"load"`
	Kernel *kernel.Request `json:"kernel,omitempty"`
}
type job struct {
	Pressure *pressure       `json:"pressure,omitempty"`
	History  []point         `json:"history,omitempty"`
	ID       string          `json:"id"`
	Task     task            `json:"task"`
	Stage    string          `json:"stage"`
	Start    int64           `json:"start"`
	End      int64           `json:"end,omitempty"`
	Error    string          `json:"error,omitempty"`
	Load     *traffic.Report `json:"load,omitempty"`
	Result   *kernel.Result  `json:"result,omitempty"`
}
type manager struct {
	mu      sync.Mutex
	s       *Server
	jobs    []job
	file    string
	cancel  context.CancelFunc
	workers []traffic.Worker
}

func newManager(s *Server) (*manager, error) {
	m := &manager{s: s, file: filepath.Join(s.cfg.State, "jobs.json")}
	b, err := os.ReadFile(m.file)
	if err == nil {
		if err = json.Unmarshal(b, &m.jobs); err != nil {
			return nil, err
		}
		for i := range m.jobs {
			if m.jobs[i].End == 0 {
				m.jobs[i].End = time.Now().UnixMilli()
				m.jobs[i].Stage = "interrupted"
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	m.workers, err = traffic.Pool(s.cfg.WorkerFile)
	return m, err
}
func (m *manager) list() []job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.jobs)
	for i := range out {
		j := &out[i]
		if j.Task.Kernel != nil {
			j.Task.Kernel = nil
		}
		j.Result = nil
		j.History = nil
		if j.Load != nil {
			x := *j.Load
			x.Rooms = nil
			x.Observed = nil
			j.Load = &x
		}
	}
	return out
}
func (m *manager) details(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	for _, j := range m.jobs {
		if j.ID == r.URL.Query().Get("id") {
			m.mu.Unlock()
			reportJSON(w, r, j)
			return
		}
	}
	m.mu.Unlock()
	deny(w, 404, "missing job")
}
func (m *manager) cancelJob(w http.ResponseWriter, r *http.Request) {
	var q struct{ ID string }
	if !parse(w, r, &q) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil || len(m.jobs) == 0 || m.jobs[0].ID != q.ID {
		deny(w, 409, "job is not running")
		return
	}
	m.cancel()
	reply(w, true)
}
func (m *manager) handle(w http.ResponseWriter, r *http.Request) {
	var t task
	if !parse(w, r, &t) {
		return
	}
	switch t.Kind {
	case "load":
		if err := t.Load.Validate(); err != nil {
			deny(w, 400, err.Error())
			return
		}
		if t.Load.Room != "" {
			found := false
			seats, _ := m.s.store.list()
			for _, a := range seats {
				if a.Room == t.Load.Room && a.Mode != "vpn" && a.active() {
					found = true
				}
			}
			if !found {
				deny(w, 400, "choose an active QA room")
				return
			}
		}
		t.Kernel = nil
	case "kernel", "preflight":
		if t.Kernel == nil {
			deny(w, 400, "missing scenario")
			return
		}
		tree, err := kernel.Compile(*t.Kernel)
		if err != nil {
			deny(w, 400, err.Error())
			return
		}
		if t.Kind == "preflight" {
			reply(w, tree)
			return
		}
		if m.s.cfg.KernelSocket == "" {
			deny(w, 503, "kernel executor is not configured")
			return
		}
	default:
		deny(w, 400, "unknown task")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		deny(w, 409, "another QA task is active")
		return
	}
	j := job{ID: "r" + random(7), Task: t, Start: time.Now().UnixMilli(), Stage: "starting"}
	next := append([]job{j}, m.jobs[:min(len(m.jobs), 29)]...)
	if err := writeJSON(m.file, next); err != nil {
		deny(w, 503, "could not persist job")
		return
	}
	m.jobs = next
	ctx, cancel := context.WithCancel(m.s.ctx)
	m.cancel = cancel
	go m.run(ctx, j)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	reply(w, j)
}
func (m *manager) run(ctx context.Context, j job) {
	_ = m.s.store.change("operator", "started", j.ID, j.Task.Kind, nil)
	update := func(x job) { m.mu.Lock(); defer m.mu.Unlock(); m.jobs[0] = x }
	if j.Task.Kind == "load" {
		var report traffic.Report
		stats := newSampling(j.Task.Load)
		runCtx, stop := context.WithCancel(ctx)
		var current atomic.Pointer[pressure]
		done := make(chan struct{})
		go func() {
			defer close(done)
			m.s.watchPressure(runCtx, stop, current.Store)
		}()
		progress := func(v traffic.Report) {
			stats.add(j.Start, v)
			x := j
			x.Pressure = current.Load()
			x.Stage = v.Stage
			x.Load = &v
			x.History = slices.Clone(stats.history)
			update(x)
		}
		if len(m.workers) > 0 {
			report = traffic.Dispatch(runCtx, traffic.Work{ID: j.ID, Plan: j.Task.Load}, m.workers, progress)
		} else {
			t := traffic.Test{Target: m.s.cfg.Target, Pattern: m.s.cfg.Pattern, Run: j.ID, Plan: j.Task.Load}
			report = t.RunToCompletion(runCtx, progress)
		}
		stop()
		<-done
		j.Pressure = current.Load()
		if j.Pressure != nil && j.Pressure.Reason != "" && ctx.Err() == nil {
			report.Stage = "failed"
			report.Error = j.Pressure.Reason
			if !report.Released {
				report.Error += ". Worker release not confirmed"
			}
		}
		j.History = stats.history
		if ctx.Err() == nil && len(report.Rooms) > 0 {
			j.Stage = "reconciling"
			checkpoint := report
			j.Load = &checkpoint
			update(j)
			report = m.reconcile(ctx, report)
		}
		j.Stage = report.Stage
		j.Error = report.Error
		j.Load = &report
		if j.Stage == "passed" && (report.ObserverRooms != j.Task.Load.Rooms || report.ObserverPeers < report.Joined || report.ObserverPartial) {
			j.Stage = "incomplete"
			j.Error = "media passed; observer has missing or partial room data"
		}
	} else {
		j.Stage = "isolating"
		update(j)
		result, err := runKernel(ctx, m.s.cfg.KernelSocket, *j.Task.Kernel)
		j.Result = &result
		j.Stage = "passed"
		if err != nil {
			j.Error = err.Error()
			j.Stage = "failed"
		} else if result.Error != "" || !result.Released {
			j.Stage = "failed"
			j.Error = result.Error
			if j.Error == "" {
				j.Error = "cleanup not confirmed"
			}
		}
	}
	if ctx.Err() != nil {
		j.Stage = "canceled"
	}
	j.End = time.Now().UnixMilli()
	_ = m.s.store.change("operator", j.Stage, j.ID, j.Task.Kind, nil)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[0] = j
	if writeJSON(m.file, m.jobs) != nil {
		m.jobs[0].Error = "report persistence failed"
		m.jobs[0].Stage = "failed"
	}
	m.cancel()
	m.cancel = nil
}
func (m *manager) reconcile(ctx context.Context, r traffic.Report) traffic.Report {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for n := 0; n < 6; n++ {
		select {
		case <-ctx.Done():
			return r
		case <-time.After(1300 * time.Millisecond):
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", m.s.cfg.Collector+"/api/report?from="+millis(r.Start-1000)+"&to="+millis(time.Now().UnixMilli()+1), nil)
		req.Header.Set("Authorization", "Bearer "+m.s.cfg.ReadKey)
		res, err := m.s.client.Do(req)
		if err != nil {
			continue
		}
		var data struct {
			Partial bool
			Rooms   []traffic.RoomReport
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&data)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			continue
		}
		reconcileRooms(&r, data.Rooms, data.Partial)
		if !data.Partial && r.ObserverRooms == r.Plan.Rooms && r.ObserverPeers >= r.Joined {
			return r
		}
	}
	return r
}

// The socket accepts one process per connection. An idle acknowledgement
// is possible only after the canceled service and its private cgroup exited.
func waitForIdle(t *http.Transport) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(240 * time.Millisecond):
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://kernel/idle", nil)
			res, err := t.RoundTrip(req)
			if err != nil {
				continue
			}
			res.Body.Close()
			if res.StatusCode == http.StatusNoContent {
				return true
			}
			if res.StatusCode == http.StatusForbidden {
				return false
			}
		}
	}
}
func millis(n int64) string { b, _ := json.Marshal(n); return string(b) }
func runKernel(ctx context.Context, path string, q kernel.Request) (kernel.Result, error) {
	var result kernel.Result
	if _, err := kernel.Compile(q); err != nil {
		return result, err
	}
	t := &http.Transport{DisableKeepAlives: true, DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(c, "unix", path)
	}}
	defer t.CloseIdleConnections()
	b, _ := json.Marshal(q)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(q.Scenario.Duration)*time.Millisecond+120*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://kernel/run", bytes.NewReader(b))
	res, err := t.RoundTrip(req)
	if ctx.Err() != nil {
		if res != nil {
			res.Body.Close()
		}
		result.Stopped = true
		result.Fingerprint = q.Scenario.Fingerprint()
		result.Released = waitForIdle(t)
		if !result.Released {
			return result, errors.New("could not confirm kernel release")
		}
		return result, nil
	}
	if err != nil {
		return result, errors.New("kernel executor unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&result) != nil {
		return result, errors.New("kernel executor refused the request")
	}
	return result, nil
}
