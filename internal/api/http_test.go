package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lk-network-lab/internal/library"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/runner"
	"lk-network-lab/internal/scenario"
)

const local = "127.0.0.1:18791"
const trusted = "192.0.2.20:8790"

func fixture(t *testing.T) (*Jobs, http.Handler) {
	h, err := result.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scenarios, err := library.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jobs := New(h, scenarios, []runner.Build{{Name: "a", SFU: "private-path"}, {Name: "b"}})
	t.Cleanup(jobs.Close)
	return jobs, jobs.Handler(local, trusted)
}
func call(t *testing.T, h http.Handler, method, path string, payload any, status int) string {
	t.Helper()
	data, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, "http://"+trusted+path, strings.NewReader(string(data)))
	r.Header.Set("X-Lab", "1")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://"+trusted)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s returned %d instead of %d: %s", path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}
func TestRejectCrossOriginAndInvalidPlans(t *testing.T) {
	_, h := fixture(t)
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "attacker.invalid" },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Set("Origin", "http://other.invalid") },
		func(r *http.Request) { r.Header.Del("X-Lab") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := httptest.NewRequest("POST", "http://"+local+"/api/run", strings.NewReader("{}"))
		r.Header.Set("X-Lab", "1")
		r.Header.Set("Content-Type", "application/json")
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	catalog := call(t, h, "GET", "/api/catalog", nil, 200)
	if strings.Contains(catalog, "private-path") {
		t.Fatal("exposed build location")
	}
	call(t, h, "POST", "/api/run", map[string]any{"scenario": scenario.Presets()[0], "repeat": 1, "sfu": "override"}, 400)
	call(t, h, "POST", "/api/run", Request{Plan: scenario.Presets()[0], Repeat: 21}, 400)
	call(t, h, "GET", "/api/runs/bad", nil, 404)
	call(t, h, "POST", "/api/derive", map[string]any{"trace": map[string]any{"format": "lk-trace-v1", "durationMs": 12000, "rows": []map[string]any{{"kind": "networkTrace", "at": 10000, "dir": "down", "origin": "client", "detail": map[string]any{"bufferMs": 40, "decoded": 20, "concealed": 5, "targetKbps": 800}}}}}, 200)
}
func TestOneJobAndCancellation(t *testing.T) {
	j, h := fixture(t)
	started := make(chan struct{})
	j.run = func(ctx context.Context, b runner.Build, p scenario.Plan, notify runner.Notify) (*result.Run, error) {
		notify(runner.Progress{Phase: "running"})
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	req := Request{Plan: scenario.Presets()[0], Repeat: 1}
	call(t, h, "POST", "/api/run", req, 202)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	call(t, h, "POST", "/api/run", req, 409)
	call(t, h, "GET", "/api/active/"+j.status().ID, nil, 200)
	call(t, h, "GET", "/api/active/other", nil, 404)
	call(t, h, "POST", "/api/cancel", map[string]string{"id": "wrong"}, 409)
	call(t, h, "POST", "/api/cancel", map[string]string{"id": j.status().ID}, 202)
	j.Close()
	if j.status().Phase != "cancelled" || len(j.history.List()) > 0 {
		t.Fatal(j.status())
	}
}
func TestAlternatingBuildsAndStoredResults(t *testing.T) {
	j, h := fixture(t)
	var runs atomic.Int64
	j.run = func(ctx context.Context, b runner.Build, p scenario.Plan, notify runner.Notify) (*result.Run, error) {
		n := runs.Add(1)
		r := &result.Run{Plan: p, Fingerprint: p.Fingerprint(), ID: fmt.Sprintf("%016x", n), Start: n, End: 5000 + n, Build: b.Name}
		r.Rows = []result.Row{{At: n + 4000, Origin: "client", Peer: "viewer", Dir: "down", Kind: "sample", Packets: 500, Lost: 12}}
		r.Compute()
		return r, nil
	}
	call(t, h, "POST", "/api/run", Request{Plan: scenario.Presets()[1], Repeat: 2, Compare: true}, 202)
	select {
	case <-j.done:
	case <-time.After(3 * time.Second):
		t.Fatal("job timeout")
	}
	job := j.status()
	if job.Phase != "complete" || len(job.Runs) != 4 {
		t.Fatal(job)
	}
	for i, id := range job.Runs {
		call(t, h, "GET", "/api/runs/"+id+"/trace/viewer", nil, 200)
		call(t, h, "GET", "/api/runs/"+id+"/trace/absent", nil, 400)
		raw := call(t, h, "GET", "/api/runs/"+id, nil, 200)
		r, err := result.Decode([]byte(raw))
		if err != nil || r.Build != j.builds[i%2].Name {
			t.Fatal(err)
		}
	}
	call(t, h, "POST", "/api/compare", map[string]any{"ids": job.Runs}, 200)
	call(t, h, "POST", "/api/compare", map[string]any{"ids": append(job.Runs, job.Runs[0])}, 400)
	call(t, h, "GET", "/api/status", nil, 200)
}
