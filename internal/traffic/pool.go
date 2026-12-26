package traffic

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"lk-network-lab/internal/scenario"
)

type Work struct {
	Coordinated bool   `json:"coordinated,omitempty"`
	ID          string `json:"id"`
	Plan        Plan   `json:"plan"`
	Offset      int    `json:"offset"`
}
type Worker struct {
	Address string `json:"address"`
	Token   string `json:"token"`
	CA      string `json:"ca,omitempty"`
	client  *http.Client
}

func Pool(path string) ([]Worker, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var workers []Worker
	if json.Unmarshal(b, &workers) != nil || len(workers) < 1 || len(workers) > 16 {
		return nil, errors.New("need 1-16 test workers")
	}
	addresses := map[string]bool{}
	for i := range workers {
		w := &workers[i]
		if addresses[w.Address] {
			return nil, errors.New("duplicate worker endpoint")
		}
		addresses[w.Address] = true
		if len(w.Token) < 32 {
			return nil, errors.New("missing worker token")
		}
		tr := &http.Transport{ResponseHeaderTimeout: 10 * time.Second}
		if strings.HasPrefix(w.Address, "/") {
			file := w.Address
			w.Address = "http://worker"
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", file)
			}
		} else {
			u, err := url.Parse(w.Address)
			if err != nil || u.Scheme != "https" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
				return nil, errors.New("worker requires private Unix socket or HTTPS origin")
			}
			if w.CA != "" {
				roots := x509.NewCertPool()
				pem, err := os.ReadFile(w.CA)
				if err != nil || !roots.AppendCertsFromPEM(pem) {
					return nil, errors.New("bad worker trust file")
				}
				tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			}
		}
		w.client = &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return workers, nil
}
func Handler(target Target, p Pattern, token string) http.Handler {
	var lock sync.Mutex
	mux := http.NewServeMux()
	var active struct {
		sync.Mutex
		id     string
		finish chan struct{}
	}
	mux.HandleFunc("POST /finish/{id}", func(w http.ResponseWriter, r *http.Request) {
		if len(token) < 32 || subtle.ConstantTimeCompare([]byte("Bearer "+token), []byte(r.Header.Get("Authorization"))) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		active.Lock()
		defer active.Unlock()
		if active.id != r.PathValue("id") || active.finish == nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		close(active.finish)
		active.finish = nil
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /idle", func(w http.ResponseWriter, r *http.Request) {
		if len(token) < 32 || subtle.ConstantTimeCompare([]byte("Bearer "+token), []byte(r.Header.Get("Authorization"))) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !lock.TryLock() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		lock.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		if len(token) < 32 || subtle.ConstantTimeCompare([]byte("Bearer "+token), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "denied", 403)
			return
		}
		var q Work
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || q.Plan.Validate() != nil || !scenario.ValidID(q.ID) || q.Offset < 0 || q.Offset > 300-q.Plan.Rooms {
			http.Error(w, "invalid", 400)
			return
		}
		if !lock.TryLock() {
			http.Error(w, "busy", 409)
			return
		}
		defer lock.Unlock()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		w.Header().Set("Content-Type", "application/x-ndjson")
		send := func(r Report) {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			if json.NewEncoder(w).Encode(r) != nil || http.NewResponseController(w).Flush() != nil {
				cancel()
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		}
		test := Test{Run: q.ID, Plan: q.Plan, Offset: q.Offset, Target: target, Pattern: p}
		if q.Coordinated {
			active.Lock()
			active.id = q.ID
			active.finish = make(chan struct{})
			test.finish = active.finish
			active.Unlock()
			defer func() { active.Lock(); active.id = ""; active.finish = nil; active.Unlock() }()
		}
		send(test.RunToCompletion(ctx, send))
	})
	return mux
}

// Release only the matching run. A delayed request cannot stop the next job.
func (w Worker) finish(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", w.Address+"/finish/"+id, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.Token)
	res, err := w.client.Do(req)
	if err != nil {
		return errors.New("worker release unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return errors.New("worker refused coordinated release")
	}
	return nil
}
func (w Worker) ready(ctx context.Context) bool {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.Address+"/idle", nil)
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+w.Token)
		r, err := w.client.Do(req)
		if err != nil {
			return false
		}
		r.Body.Close()
		if r.StatusCode == http.StatusNoContent {
			return true
		}
		if r.StatusCode != http.StatusConflict {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
	}
}
func (w Worker) call(ctx context.Context, q Work, on func(Report)) error {
	b, _ := json.Marshal(q)
	req, err := http.NewRequestWithContext(ctx, "POST", w.Address+"/run", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.Token)
	res, err := w.client.Do(req)
	if err != nil {
		return errors.New("worker unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("worker refused task (%d)", res.StatusCode)
	}
	in := bufio.NewScanner(res.Body)
	for in.Scan() {
		var r Report
		if json.Unmarshal(in.Bytes(), &r) != nil || r.ID != q.ID || r.Plan != q.Plan {
			return errors.New("unexpected worker report")
		}
		if r.End > 0 && r.Stage == "passed" {
			n := q.Plan.Peers * q.Plan.Rooms
			if r.Active != n || r.ServerActive != n || r.Joined != n || r.Publishing != q.Plan.Publishers*q.Plan.Rooms || r.RecentEdges != q.Plan.Edges() || len(r.Rooms) != q.Plan.Rooms || r.Failed != 0 || r.Packets < 1 || !r.Released {
				return errors.New("worker final counts did not match the shard")
			}
		}
		on(r)
		if r.End > 0 {
			return nil
		}
	}
	return errors.New("worker disconnected")
}
func shards(q Work, n int) []Work {
	n = min(n, q.Plan.Rooms, q.Plan.Rate)
	out := make([]Work, n)
	offset := q.Offset
	for i := 0; i < n; i++ {
		slot := q
		slot.Coordinated = n > 1
		slot.Offset = offset
		slot.Plan.Rooms = q.Plan.Rooms / n
		if i < q.Plan.Rooms%n {
			slot.Plan.Rooms++
		}
		slot.Plan.Rate = q.Plan.Rate / n
		if i < q.Plan.Rate%n {
			slot.Plan.Rate++
		}
		out[i] = slot
		offset += slot.Plan.Rooms
	}
	return out
}
func Combine(q Work, list []Report) Report {
	r := Report{ID: q.ID, Plan: q.Plan, Stage: "passed"}
	for _, v := range list {
		if r.Start == 0 || v.Start > 0 && v.Start < r.Start {
			r.Start = v.Start
		}
		r.End = max(v.End, r.End)
		r.HoldAt = max(v.HoldAt, r.HoldAt)
		if v.Stage == "failed" || v.Error != "" {
			r.Error = v.Error
			r.Stage = "failed"
		} else if r.Stage != "failed" && v.Stage != "passed" {
			r.Stage = v.Stage
		}
		r.Joined += v.Joined
		r.Active += v.Active
		r.Publishing += v.Publishing
		r.Receivers += v.Receivers
		r.Edges += v.Edges
		r.RecentEdges += v.RecentEdges
		r.Bytes += v.Bytes
		r.Packets += v.Packets
		r.Reconnects += v.Reconnects
		r.Failed += v.Failed
		r.RoomCount += v.RoomCount
		if r.ServerActive < 0 || v.ServerActive < 0 {
			r.ServerActive = -1
		} else {
			r.ServerActive += v.ServerActive
		}
		// Percentiles from distinct workers cannot be merged. Report the worst shard.
		r.P50 = max(r.P50, v.P50)
		r.P95 = max(r.P95, v.P95)
		r.FirstRTP = max(r.FirstRTP, v.FirstRTP)
		r.Rooms = append(r.Rooms, v.Rooms...)
	}
	if r.Stage == "" {
		r.Stage = "ramp"
	}
	slices.Sort(r.Rooms)
	return r
}
func allHolding(list []Report) bool {
	for _, r := range list {
		if r.Stage != "holding" {
			return false
		}
	}
	return true
}

// Start the common steady interval when the slowest generator has reached
// its holding phase. This uses the controller's monotonic clock, independent
// of clock offsets, different ramp rates and RTTs between the machines.
func finishTogether(ctx context.Context, workers []Worker, q Work, beginRelease func()) error {
	timer := time.NewTimer(time.Duration(q.Plan.Seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	beginRelease()
	errs := make(chan error, len(workers))
	for _, w := range workers {
		go func() { errs <- w.finish(ctx, q.ID) }()
	}
	for range workers {
		if err := <-errs; err != nil {
			return err
		}
	}
	return nil
}

func Dispatch(parent context.Context, q Work, workers []Worker, notify func(Report)) Report {
	if len(workers) == 0 || q.Plan.Validate() != nil || !scenario.ValidID(q.ID) || q.Offset < 0 || q.Offset > 300-q.Plan.Rooms {
		now := time.Now().UnixMilli()
		return Report{ID: q.ID, Plan: q.Plan, Start: now, End: now, Stage: "failed", Error: "no worker or invalid task"}
	}
	started := time.Now().UnixMilli()
	tasks := shards(q, len(workers))
	ramp := 0
	for _, t := range tasks {
		ramp = max(ramp, t.Plan.Rooms*t.Plan.Peers/t.Plan.Rate)
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(ramp+q.Plan.Seconds+150)*time.Second)
	defer cancel()
	var holdAt int64
	var releasing bool
	var coordinationError error
	var wg sync.WaitGroup
	var mu sync.Mutex
	list := make([]Report, len(tasks))
	for i, task := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := workers[i].call(ctx, task, func(v Report) {
				mu.Lock()
				defer mu.Unlock()
				if len(tasks) > 1 && v.End > 0 && v.Stage == "passed" && !releasing {
					v.Stage = "failed"
					v.Error = "worker left before the common steady interval ended"
				}
				list[i] = v
				if holdAt == 0 && allHolding(list) {
					holdAt = time.Now().UnixMilli()
					if len(tasks) > 1 {
						wg.Add(1)
						go func() {
							defer wg.Done()
							err := finishTogether(ctx, workers[:len(tasks)], q, func() { mu.Lock(); releasing = true; mu.Unlock() })
							if err != nil && ctx.Err() == nil {
								coordinationError = err
								cancel()
							}
						}()
					}
				}
				if v.End > 0 && v.Stage != "passed" {
					cancel()
				}
				all := Combine(q, list)
				all.Start, all.HoldAt = started, holdAt
				if holdAt == 0 && len(tasks) > 1 && all.Stage == "holding" {
					all.Stage = "warming"
				}
				all.End = 0
				notify(all)
			})
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				if ctx.Err() == nil {
					list[i].Stage = "failed"
					list[i].Error = err.Error()
					cancel()
				}
			}
		}()
	}
	wg.Wait()
	out := Combine(q, list)
	out.Start, out.HoldAt = started, holdAt
	if coordinationError != nil {
		out.Stage = "failed"
		out.Error = coordinationError.Error()
	}
	if parent.Err() != nil || out.Stage != "passed" {
		if parent.Err() != nil {
			out.Stage = "canceled"
			out.Error = ""
		} else if out.Error == "" {
			out.Stage = "failed"
			out.Error = "worker deadline exceeded"
		}
		// A successful acknowledgment means all the worker's rooms have disconnected.
		stopCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		out.Released = true
		for i := range tasks {
			if !list[i].Released && !workers[i].ready(stopCtx) {
				out.Released = false
				out.Error = "worker release not confirmed"
			}
		}
	}
	if out.Stage == "passed" && (len(slices.Compact(slices.Clone(out.Rooms))) != q.Plan.Rooms || out.RecentEdges != q.Plan.Edges() || out.ServerActive != q.Plan.Rooms*q.Plan.Peers) {
		out.Stage = "failed"
		out.Error = "worker results overlap or miss participants"
	}
	if out.Stage == "passed" {
		out.Released = true
	}
	out.End = time.Now().UnixMilli()
	return out
}
