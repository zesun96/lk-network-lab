package cases

import (
	"errors"
	"os"
	"testing"

	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

func fixture() (Draft, *result.Run, Trial) {
	p := scenario.Base("incident", 12000)
	d := Draft{Title: "sample", Focus: "viewer", Metric: "gapMs", Threshold: 1200, Plan: p}
	q := &result.Quality{Frames: 60, MaxFrameGap: 1200, Samples: 5, Flowing: true}
	run := &result.Run{ID: "01de45ab1f34efab", Plan: p, Fingerprint: p.Fingerprint(), Build: "baseline", Revision: "r1", JS: "v1", Browser: "chrome", Start: 1000, End: 13000, Quality: map[string]*result.Quality{"viewer": q}, Windows: []result.Interval{{At: 12000}}}
	return d, run, Trial{Job: "j", Attempt: 1, Build: "baseline", Revision: "r1", Verdict: "running"}
}

func TestEvidence(t *testing.T) {
	tests := []struct {
		name            string
		mutate          func(*Draft, *result.Run, *result.Quality)
		verdict, reason string
	}{
		{"boundary", func(*Draft, *result.Run, *result.Quality) {}, "reproduced", ""},
		{"under", func(d *Draft, r *result.Run, q *result.Quality) { d.Threshold++ }, "clear", ""},
		{"wrong version", func(d *Draft, r *result.Run, q *result.Quality) { r.Revision = "r2" }, "insufficient", "mismatch"},
		{"wrong plan", func(d *Draft, r *result.Run, q *result.Quality) { r.Plan.Seed++ }, "insufficient", "mismatch"},
		{"partial", func(d *Draft, r *result.Run, q *result.Quality) { r.Truncated = true }, "insufficient", "incomplete"},
		{"short", func(d *Draft, r *result.Run, q *result.Quality) { r.Windows[0].At = 4000 }, "insufficient", "incomplete"},
		{"missing frames", func(d *Draft, r *result.Run, q *result.Quality) { q.Frames = 0 }, "insufficient", "missingMedia"},
		{"missing telemetry", func(d *Draft, r *result.Run, q *result.Quality) { q.Samples = 0 }, "insufficient", "missingMedia"},
		{"missing recovery", func(d *Draft, r *result.Run, q *result.Quality) { d.Metric = "recoveryMs"; q.Reconnects = 1 }, "insufficient", "unrecovered"},
		{"not flowing", func(d *Draft, r *result.Run, q *result.Quality) {
			d.Metric = "notFlowing"
			d.Threshold = 1
			q.Flowing = false
		}, "reproduced", ""},
		{"missing RTT", func(d *Draft, r *result.Run, q *result.Quality) { d.Metric = "rttMs" }, "insufficient", "missingRtt"},
		{"no clean verdict", func(d *Draft, r *result.Run, q *result.Quality) { q.Flowing = false; q.MaxFrameGap = 500 }, "insufficient", "unrecovered"},
		{"injection", func(d *Draft, r *result.Run, q *result.Quality) { r.Applied = []result.Change{{Index: 1}} }, "insufficient", "injection"},
		{"no reconnect", func(d *Draft, r *result.Run, q *result.Quality) { d.Metric = "reconnects"; d.Threshold = 1 }, "clear", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, v := fixture()
			tt.mutate(&d, r, r.Quality["viewer"])
			got := d.Evaluate(v, r)
			if got.Verdict != tt.verdict || got.Reason != tt.reason {
				t.Fatal(got)
			}
		})
	}
}

func TestCaseRetentionAndRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, r, v := fixture()
	c, err := s.Create(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Plan.Links[1].Down.Loss = 20
	if _, err = s.Get("../unsafe"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = s.Record(c.ID, v); err != nil {
		t.Fatal(err)
	}
	if err = s.Record(c.ID, c.Evaluate(v, r)); err != nil {
		t.Fatal(err)
	}
	if err = s.Record(c.ID, v); !errors.Is(err, ErrConflict) {
		t.Fatal("overwrote completed attempt")
	}
	v.Attempt = 2
	if err = s.Record(c.ID, v); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.Get(c.ID)
	if err != nil || len(after.Trials) != 2 || after.Trials[0].Reason != "interrupted" || after.Plan.Links[1].Down.Loss != 0 {
		t.Fatal(after, err)
	}
	if err = s.Delete(c.ID, "bad"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err = s.Delete(c.ID, c.Fingerprint); err != nil || len(s.List()) != 0 {
		t.Fatal(err)
	}
}
func TestComparison(t *testing.T) {
	v := []Trial{{Build: "a", Revision: "1", SDK: "v1", Verdict: "clear"}, {Build: "a", Revision: "1", SDK: "v2", Verdict: "reproduced"}, {Build: "a", Revision: "1", SDK: "v2", Verdict: "insufficient"}, {Build: "a", Revision: "2", SDK: "v2", Verdict: "failed"}}
	g := Compare(v)
	if len(g) != 3 || g[0].Clear != 1 || g[1].Reproduced != 1 || g[1].Insufficient != 1 || g[2].Failed != 1 {
		t.Fatal(g)
	}
}
