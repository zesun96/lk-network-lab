package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"lk-network-lab/internal/cases"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/runner"
	"lk-network-lab/internal/scenario"
)

func TestRunPinnedCase(t *testing.T) {
	j, _ := fixture(t)
	store, err := cases.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := j.WithCases(store).Handler(local, trusted)
	var runs atomic.Int64
	wait := make(chan struct{})
	resume := make(chan struct{})
	j.run = func(ctx context.Context, b runner.Build, p scenario.Plan, notify runner.Notify) (*result.Run, error) {
		i := runs.Add(1)
		if i == 1 {
			close(wait)
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		gap := int64(2500)
		if b.Name == "b" {
			gap = 150
		}
		return &result.Run{ID: fmt.Sprintf("%016x", i), JS: "v1", Browser: "chrome", Plan: p, Build: b.Name, Revision: b.Revision, Fingerprint: p.Fingerprint(), Start: 100, End: 100 + int64(p.Duration), Windows: []result.Interval{{At: p.Duration}}, Quality: map[string]*result.Quality{"sender": {Samples: 4}, "viewer": {Frames: 20, Flowing: true, Samples: 3, MaxFrameGap: gap}}}, nil
	}
	d := cases.Draft{Title: "Playback incident", Focus: "viewer", Metric: "gapMs", Threshold: 2000, Plan: scenario.Base("seed", 5000)}
	var c cases.Record
	if err = json.Unmarshal([]byte(call(t, h, "POST", "/api/cases", d, 201)), &c); err != nil {
		t.Fatal(err)
	}
	base := "/api/cases/" + c.ID
	req := map[string]any{"repeat": 2, "compare": true, "fingerprint": c.Fingerprint}
	call(t, h, "POST", base+"/run", map[string]any{"repeat": 1, "fingerprint": "stale"}, 409)
	call(t, h, "POST", base+"/run", map[string]any{"repeat": 1, "fingerprint": c.Fingerprint, "scenario": d.Plan}, 400)
	call(t, h, "POST", base+"/run", req, 202)
	select {
	case <-wait:
	case <-time.After(3 * time.Second):
		t.Fatal("not started")
	}
	del := map[string]string{"fingerprint": c.Fingerprint}
	call(t, h, "POST", base+"/delete", del, 409)
	call(t, h, "POST", base+"/run", req, 409)
	close(resume)
	select {
	case <-j.done:
	case <-time.After(6 * time.Second):
		t.Fatal("not finished")
	}
	var output struct {
		cases.Record
		Groups []cases.Comparison `json:"groups"`
	}
	if err = json.Unmarshal([]byte(call(t, h, "GET", base, nil, 200)), &output); err != nil {
		t.Fatal(err)
	}
	if j.status().Phase != "complete" || len(output.Trials) != 4 || len(output.Groups) != 2 || output.Groups[0].Clear != 2 || output.Groups[1].Reproduced != 2 {
		t.Fatal(j.status(), output)
	}
	data, err := j.history.Read(output.Trials[0].Run)
	if err != nil {
		t.Fatal(err)
	}
	r, err := result.Decode(data)
	if err != nil || r.CaseID != c.ID {
		t.Fatal(err, r)
	}
	call(t, h, "POST", base+"/delete", del, 200)
	call(t, h, "GET", base, nil, 404)
	call(t, h, "GET", "/api/runs/"+r.ID, nil, 200)
}
