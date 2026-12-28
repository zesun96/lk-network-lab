// Package api schedules one local browser experiment at a time.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"time"

	"lk-network-lab/internal/library"
	"lk-network-lab/internal/physical"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/runner"
	"lk-network-lab/internal/scenario"
)

type Request struct {
	Plan    scenario.Plan `json:"scenario"`
	Repeat  int           `json:"repeat"`
	Compare bool          `json:"compare"`
}
type Job struct {
	runner.Progress
	ID          string   `json:"id"`
	Start       int64    `json:"start"`
	Name        string   `json:"name"`
	Fingerprint string   `json:"fingerprint"`
	Duration    int      `json:"durationMs"`
	Build       string   `json:"build"`
	Total       int      `json:"total"`
	Index       int      `json:"index"`
	Runs        []string `json:"runs"`
	Error       string   `json:"error,omitempty"`
	Active      bool     `json:"active"`
}
type execute func(context.Context, runner.Build, scenario.Plan, runner.Notify) (*result.Run, error)
type Jobs struct {
	physical   *physical.Controller
	virtual    *physical.Controller
	mu         sync.Mutex
	job        Job
	activePlan *scenario.Plan
	run        execute
	builds     []runner.Build
	history    *result.History
	scenarios  *library.Store
	cancel     context.CancelFunc
	done       chan struct{}
	closed     bool
}

func New(history *result.History, scenarios *library.Store, builds []runner.Build) *Jobs {
	return &Jobs{history: history, scenarios: scenarios, builds: slices.Clone(builds), run: runner.Run}
}

var ErrBusy = errors.New("another experiment is active or the service is shutting down")

func (j *Jobs) status() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.copy()
}
func (j *Jobs) copy() Job {
	out := j.job
	out.Runs = slices.Clone(out.Runs)
	return out
}
func (j *Jobs) Start(req Request) (Job, error) {
	if err := req.Plan.Validate(); err != nil {
		return Job{}, err
	}
	if req.Repeat < 1 || req.Repeat > 20 {
		return Job{}, errors.New("repeat must be 1..20")
	}
	n := 1
	if req.Compare {
		n = 2
	}
	if len(j.builds) < n {
		return Job{}, errors.New("requested build is not configured")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.job.Active {
		return Job{}, ErrBusy
	}
	var id [8]byte
	rand.Read(id[:])
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	j.activePlan = &req.Plan
	j.done = make(chan struct{})
	j.job = Job{ID: hex.EncodeToString(id[:]), Start: time.Now().UnixMilli(), Name: req.Plan.Name, Duration: req.Plan.Duration, Fingerprint: req.Plan.Fingerprint(), Total: req.Repeat * n, Active: true, Runs: []string{}, Progress: runner.Progress{Phase: "queued"}}
	go j.loop(ctx, req, j.builds[:n])
	return j.copy(), nil
}
func (j *Jobs) loop(ctx context.Context, req Request, builds []runner.Build) {
	var err error
	defer func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.job.Active = false
		j.activePlan = nil
		switch {
		case ctx.Err() != nil:
			j.job.Phase = "cancelled"
		case err != nil:
			j.job.Phase = "failed"
			j.job.Error = err.Error()
		default:
			j.job.Phase = "complete"
		}
		j.cancel()
		close(j.done)
	}()
	for i := 0; i < req.Repeat; i++ {
		for _, b := range builds {
			if ctx.Err() != nil {
				return
			}
			j.mu.Lock()
			j.job.Build = b.Name
			j.job.Index++
			j.job.Progress = runner.Progress{Phase: "starting"}
			j.mu.Unlock()
			var run *result.Run
			run, err = j.run(ctx, b, req.Plan, func(progress runner.Progress) {
				j.mu.Lock()
				j.job.Progress = progress
				j.mu.Unlock()
			})
			if err != nil || ctx.Err() != nil {
				return
			}
			if err = j.history.Save(run); err != nil {
				return
			}
			j.mu.Lock()
			j.job.Runs = append(j.job.Runs, run.ID)
			j.mu.Unlock()
		}
	}
}
func (j *Jobs) Cancel(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.job.ID != id || !j.job.Active {
		return false
	}
	j.cancel()
	return true
}
func (j *Jobs) Close() {
	j.mu.Lock()
	j.closed = true
	done := j.done
	if j.job.Active {
		j.cancel()
	}
	j.mu.Unlock()
	if done != nil {
		<-done
	}
}
