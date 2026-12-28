package physical

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"lk-network-lab/internal/physnet"
	"lk-network-lab/internal/scenario"
)

type shaper interface {
	Check(context.Context, physnet.Target) error
	Apply(context.Context, physnet.Target, scenario.Profile, scenario.Profile) error
	Stats(context.Context) (physnet.Counters, physnet.Counters, error)
	Clear(context.Context) error
}

const recoveryFailed = "gateway recovery failed; inspect local journal"

var leaseLost = errors.New("controller lease expired")

type execution struct {
	mu        sync.Mutex
	progress  Progress
	confirmed []int
	id        string
	cancel    context.CancelCauseFunc
	renew     chan struct{}
	done      chan struct{}
}

func (x *execution) snapshot(h *Hello) {
	x.mu.Lock()
	defer x.mu.Unlock()
	h.RunID = x.id
	h.Progress = x.progress
	h.Confirmed = slices.Clone(x.confirmed)
}

func startExecution(parent context.Context, e shaper, w Work, ttl time.Duration) *execution {
	ctx, cancel := context.WithCancelCause(parent)
	x := &execution{id: w.ID, cancel: cancel, renew: make(chan struct{}, 1), done: make(chan struct{}), progress: Progress{State: "pending"}}
	// The watchdog runs independently from HTTP, the UI and all tc commands.
	go func() {
		timer := time.NewTimer(ttl)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				cancel(leaseLost)
				return
			case <-x.renew:
				timer.Reset(ttl)
			}
		}
	}()
	go func() {
		defer close(x.done)
		defer cancel(nil)
		err := x.execute(ctx, e, w)
		cleanup, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		recovery := e.Clear(cleanup)
		x.mu.Lock()
		defer x.mu.Unlock()
		switch {
		case recovery != nil:
			log.Printf("gateway recovery: %v", recovery)
			x.progress.State = "failed"
			x.progress.Error = recoveryFailed
		case errors.Is(context.Cause(ctx), leaseLost):
			x.progress.State = "expired"
			x.progress.Error = leaseLost.Error()
		case ctx.Err() != nil:
			x.progress.State = "stopped"
		case err != nil:
			log.Printf("gateway run: %v", err)
			x.progress.State = "failed"
			x.progress.Error = "gateway preflight, counter or queue failure; check gateway logs"
			if errors.Is(err, missingFlow) {
				x.progress.Error = missingFlow.Error()
			}
		default:
			x.progress.State = "completed"
		}
	}()
	return x
}

var missingFlow = errors.New("no matching direct QA media on the selected port and direction")

func (x *execution) execute(ctx context.Context, e shaper, w Work) error {
	if !reportName.MatchString(w.ID) || !portID.MatchString(w.Target) || !validClient(w.Client) {
		return errors.New("invalid target")
	}
	if w.Move != nil {
		return x.movePort(ctx, e, w)
	}
	if err := validateSteps(w.Steps, w.Duration); err != nil {
		return err
	}
	target := physnet.Target{Port: w.Target, Client: w.Client}
	if err := e.Check(ctx, target); err != nil {
		return err
	}
	var zero scenario.Profile
	if err := e.Apply(ctx, target, zero, zero); err != nil {
		return err
	}
	// Count packets through the same filters used for the planned impairment.
	needUp, needDown := false, false
	for _, s := range w.Steps {
		needUp = needUp || s.Up != zero
		needDown = needDown || s.Down != zero
	}
	baseline := time.Now()
	for {
		up, down, err := e.Stats(ctx)
		if err != nil {
			return err
		}
		if (!needUp || up.Packets > 0) && (!needDown || down.Packets > 0) && (up.Packets > 0 || down.Packets > 0) {
			break
		}
		if time.Since(baseline) > 5*time.Second {
			return missingFlow
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	start := time.Now()
	end := start.Add(time.Duration(w.Duration) * time.Millisecond)
	x.mu.Lock()
	x.progress.State = "running"
	x.mu.Unlock()
	next := 0
	sample := start
	lastSample := end.Add(-75 * time.Millisecond)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		if now.Before(end) && next < len(w.Steps) && now.Sub(start) >= time.Duration(w.Steps[next].At)*time.Millisecond {
			s := w.Steps[next]
			bounded, cancel := context.WithDeadline(ctx, end)
			err := e.Apply(bounded, target, s.Up, s.Down)
			cancel()
			if err != nil {
				return err
			}
			next++
			x.mu.Lock()
			x.progress.Applied = next
			x.confirmed = append(x.confirmed, int(time.Since(start).Milliseconds()))
			x.mu.Unlock()
		}
		// Cleanup takes precedence over reading a final counter. Bound even
		// the last two tc queries by the end of the authorized interval.
		now = time.Now()
		if !now.Before(sample) && now.Before(end) {
			bounded, cancel := context.WithDeadline(ctx, end)
			up, down, err := e.Stats(bounded)
			cancel()
			if err != nil && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			now = time.Now()
			if err == nil {
				x.mu.Lock()
				x.progress.Up = counts(up)
				x.progress.Down = counts(down)
				x.progress.Elapsed = min(w.Duration, int(now.Sub(start).Milliseconds()))
				x.mu.Unlock()
			}
			sample = now.Add(time.Second)
			if now.Before(lastSample) && sample.After(lastSample) {
				sample = lastSample
			}
		}
		if !now.Before(end) {
			x.mu.Lock()
			x.progress.Elapsed = w.Duration
			x.mu.Unlock()
			if next < len(w.Steps) {
				return errors.New("missed physical change deadline")
			}
			return nil
		}
		until := end
		if sample.Before(until) {
			until = sample
		}
		if next < len(w.Steps) {
			at := start.Add(time.Duration(w.Steps[next].At) * time.Millisecond)
			if at.Before(until) {
				until = at
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Until(until)):
		}
	}
}
