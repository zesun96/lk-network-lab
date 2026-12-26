package traffic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestShards(t *testing.T) {
	q := Work{Plan: Plan{Rooms: 17, Peers: 2, Publishers: 1, Subscriptions: 1, Rate: 7, Seconds: 12}, Offset: 13}
	for _, n := range []int{1, 3, 7, 10, 16} {
		off := q.Offset
		rate := 0
		for _, s := range shards(q, n) {
			if s.Offset != off || s.Plan.Validate() != nil {
				t.Fatal(s)
			}
			off += s.Plan.Rooms
			rate += s.Plan.Rate
		}
		if off != 30 || rate != q.Plan.Rate {
			t.Fatal(n)
		}
	}
}
func TestDispatch(t *testing.T) {
	key := strings.Repeat("a", 32)
	released := make(chan struct{})
	var once sync.Once
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/idle":
			w.WriteHeader(http.StatusNoContent)
			return
		case "/finish/run":
			once.Do(func() { close(released) })
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var q Work
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			w.WriteHeader(400)
			return
		}
		n := q.Plan.Peers * q.Plan.Rooms
		r1 := Report{Stage: "holding", ID: q.ID, Plan: q.Plan, Active: n, Joined: n, ServerActive: n, RecentEdges: q.Plan.Edges(), P95: int64(q.Offset + 1), Publishing: q.Plan.Rooms, Packets: 15}
		for i := range q.Plan.Rooms {
			r1.Rooms = append(r1.Rooms, fmt.Sprintf("RM_%d", i+q.Offset))
		}
		_ = json.NewEncoder(w).Encode(r1)
		if q.ID == "run" {
			if !q.Coordinated {
				t.Error("missing hold coordination")
			}
			w.(http.Flusher).Flush()
			select {
			case <-released:
			case <-r.Context().Done():
				return
			case <-time.After(8 * time.Second):
				t.Error("controller never finished")
				return
			}
		}
		r1.Released = true
		r1.End = 2
		r1.Stage = "passed"
		if q.ID == "missing" {
			r1.RecentEdges--
		}
		_ = json.NewEncoder(w).Encode(r1)
	}))
	defer local.Close()
	one := Worker{Address: local.URL, Token: key, client: local.Client()}
	pool := []Worker{one, one, one}
	q := Work{ID: "run", Plan: Plan{Rooms: 10, Peers: 2, Publishers: 1, Subscriptions: 1, Rate: 5, Seconds: 5}}
	start := time.Now()
	r := Dispatch(t.Context(), q, pool, func(v Report) {
		if v.End != 0 {
			t.Error("premature completion")
		}
	})
	if time.Since(start) < 5*time.Second {
		t.Fatal("early worker release")
	}
	if r.Stage != "passed" || r.P95 != 8 || len(r.Rooms) != 10 || r.Active != 20 || r.ServerActive != 20 || r.RecentEdges != 10 {
		t.Fatal(r)
	}
	q.ID = "early"
	if r = Dispatch(t.Context(), q, pool, func(Report) {}); r.Stage != "failed" {
		t.Fatal("early release accepted")
	}
	q.ID = "missing"
	if r = Dispatch(t.Context(), q, pool, func(Report) {}); r.Stage != "failed" {
		t.Fatal("incomplete worker", r)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if r = Dispatch(ctx, q, pool, func(Report) {}); r.Stage != "canceled" {
		t.Fatal("cancellation ignored")
	}
}
func TestWorkerAdmission(t *testing.T) {
	key := strings.Repeat("z", 32)
	h := Handler(Target{}, Pattern{}, key)
	for _, c := range []struct {
		body   string
		auth   bool
		status int
	}{
		{"{}", false, 403}, {`{"id":"valid","target":"x"}`, true, 400}, {`{"id":"valid","plan":{"rooms":2000}}`, true, 400},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/run", strings.NewReader(c.body))
		if c.auth {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		h.ServeHTTP(w, r)
		if w.Code != c.status {
			t.Fatal(w.Code)
		}
	}
}
