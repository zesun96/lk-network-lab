package qa

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoadLimits(t *testing.T) {
	l, err := LoadLimits(func(key string) string {
		if key == "QA_MAX_PENDING_ROWS" {
			return "900"
		}
		return ""
	})
	if err != nil || l.MinAvailableMiB != 768 || l.MaxPendingRows != 900 || l.MaxStorageErrors != 3 {
		t.Fatal(l, err)
	}
	for _, v := range []string{"-1", "0", "1.2", "NaN", "999999999999"} {
		if _, err := LoadLimits(func(string) string { return v }); err == nil {
			t.Fatal(v)
		}
	}
}
func TestBudget(t *testing.T) {
	fresh := func() budget { return budget{pressure: pressure{Limits: defaultLimits()}} }
	const okMemory = 3072 * 1024
	b := fresh()
	b.observe(okMemory, metrics{100, 10, 30, 100}, true)
	b.observe(okMemory, metrics{105, 11, 31, 5000}, true)
	b.observe(okMemory, metrics{4, 0, 0, 200}, true)
	if b.Rows != 9 || b.StorageErrors != 1 || b.Rejected != 1 || b.Resets != 1 || b.PeakPending != 5000 || b.Reason != "" {
		t.Fatal(b)
	}
	b.observe(okMemory, metrics{5, 1, 2, 100}, true)
	if !strings.Contains(b.Reason, "storage") {
		t.Fatal(b)
	}
	for _, c := range []struct {
		free, pending int64
		ok            bool
		reason        string
	}{
		{100 * 1024, 0, true, "memory"},
		{0, 0, false, "metrics"},
		{okMemory, 5000, true, "pending"},
	} {
		b := fresh()
		for n := 0; n < 2; n++ {
			b.observe(c.free, metrics{pending: c.pending}, c.ok)
		}
		b.observe(okMemory, metrics{}, true)
		for n := 0; n < 2; n++ {
			b.observe(c.free, metrics{pending: c.pending}, c.ok)
		}
		if b.Reason != "" {
			t.Fatalf("transient stopped run: %+v", b)
		}
		b.observe(c.free, metrics{pending: c.pending}, c.ok)
		if !strings.Contains(b.Reason, c.reason) {
			t.Fatal(b)
		}
	}
}

func TestCollectorPressureCancelsOnlyLoad(t *testing.T) {
	const raw = "observer_rows_total 10\nobserver_rejected_total 1\nobserver_storage_errors_total 2\n"
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, raw)
		switch r.URL.Path {
		case "/metrics":
			fmt.Fprintln(w, "observer_pending_rows 5500")
		case "/bad/metrics":
			fmt.Fprintln(w, "observer_pending_rows -1")
		}
	}))
	defer collector.Close()
	s := portal(t)
	s.cfg.Collector = collector.URL
	for _, path := range []string{"/bad", "/missing"} {
		if _, ok := readMetrics(t.Context(), s.client, collector.URL+path); ok {
			t.Fatal("invalid metrics accepted")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	run, stop := context.WithCancel(ctx)
	defer stop()
	var seen []*pressure
	s.watchPressure(run, stop, func(p *pressure) { seen = append(seen, p) })
	if ctx.Err() != nil || run.Err() == nil || len(seen) != 3 || seen[0].Samples != 1 || seen[0].Reason != "" || seen[2].Reason == "" || seen[2].PeakPending != 5500 {
		t.Fatalf("expected canceled load and live parent after 3 samples, got %d samples", len(seen))
	}
}
