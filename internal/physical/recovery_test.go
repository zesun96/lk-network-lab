package physical

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lk-network-lab/internal/physnet"
)

// The first poll returns a valid job. Then the controller disappears just
// as the gateway needs to report a failure to restore its local queues.
func TestLocalRecoveryWithoutAcknowledgement(t *testing.T) {
	t.Parallel()
	g := paired(t, openTest(t, t.TempDir()))
	g.cfg.Enabled = true
	e := &probeEngine{fail: true}
	g.engine = e
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sync" {
			t.Error("unexpected path")
		}
		var h Hello
		if err := decode(r.Body, &h); err != nil {
			t.Error(err)
			return
		}
		if h.RunID != "" {
			http.Error(w, "offline", 503)
			return
		}
		// A malformed job triggers local cleanup immediately.
		w.Write([]byte(`{"leaseId":"bad","start":{"id":"bad"}}`))
	}))
	defer s.Close()
	g.cfg.Controller = s.URL
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := g.poll(ctx); err == nil || e.cleaned != 2 {
		t.Fatalf("expected a local retry and service failure, got %v and %d cleanups", err, e.cleaned)
	}
}

type blockedSample struct{ probeEngine }

func (b *blockedSample) Stats(ctx context.Context) (u, d physnet.Counters, err error) {
	if b.count <= 1 {
		return b.probeEngine.Stats(ctx)
	}
	if _, ok := ctx.Deadline(); !ok {
		return u, d, errors.New("unbounded tc sample")
	}
	<-ctx.Done()
	return u, d, ctx.Err()
}

func TestSamplingStopsAtDeadline(t *testing.T) {
	t.Parallel()
	e := &blockedSample{probeEngine{up: true}}
	x := startExecution(t.Context(), e, Work{ID: hello().Session, Target: "a", Steps: []Step{{}}, Duration: 3000}, 8*time.Second)
	select {
	case <-x.done:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked counter delayed cleanup")
	}
	var h Hello
	x.snapshot(&h)
	if e.cleaned != 1 || h.State != "completed" || h.Elapsed != 3000 {
		t.Fatalf("missing recovery: %+v", h)
	}
}
