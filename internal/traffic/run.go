package traffic

import (
	"context"
	"sync"
	"time"

	"lk-network-lab/internal/scenario"
)

func (t Test) RunToCompletion(parent context.Context, notify func(Report)) (r Report) {
	p := t.Plan
	r = Report{ID: t.Run, Plan: p, Start: time.Now().UnixMilli(), Stage: "ramp", ServerActive: -1}
	if err := p.Validate(); err != nil || !scenario.ValidID(t.Run) || len(t.Pattern.Frames) == 0 || t.Pattern.Interval <= 0 || t.Offset < 0 {
		r.Error = "invalid load plan or media"
		r.Stage = "failed"
		r.End = r.Start
		return
	}
	n := p.Rooms * p.Peers
	rampBudget := n / p.Rate
	if t.finish != nil {
		rampBudget = 600
	}
	ctx, stop := context.WithTimeout(parent, time.Duration(rampBudget+p.Seconds+90)*time.Second)
	users := make([]*peer, n)
	defer func() {
		stop()
		var wg sync.WaitGroup
		for i := n - 1; i >= 0; i-- {
			if u := users[i]; u != nil && u.room != nil {
				wg.Add(1)
				go func() { defer wg.Done(); u.room.Disconnect() }()
				time.Sleep(6 * time.Millisecond)
			}
		}
		wg.Wait()
		r.Released = true
		r.End = time.Now().UnixMilli()
	}()
	type completion struct {
		i   int
		u   *peer
		err error
	}
	done := make(chan completion, 48)
	finish := func(d completion) {
		users[d.i] = d.u
		if d.err != nil {
			r.Failed++
		}
	}
	rate := time.NewTicker(time.Second / time.Duration(p.Rate))
	defer rate.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var started, inFlight int
	notify(r)
ramp:
	for started < n || inFlight > 0 {
		select {
		case <-ctx.Done():
			break ramp
		case <-rate.C:
			if started >= n || inFlight >= 40 {
				continue
			}
			i := started
			started++
			inFlight++
			go func() {
				u := &peer{streams: map[string]*stream{}}
				err := t.connect(ctx, i, u)
				done <- completion{i, u, err}
			}()
		case d := <-done:
			inFlight--
			finish(d)
			if r.Failed >= 4 {
				r.Error = "join failure budget reached"
				stop()
				break ramp
			}
		case <-tick.C:
			sample(&r, users)
			notify(r)
		}
	}
	for ; inFlight > 0; inFlight-- {
		finish(<-done)
	}
	if ctx.Err() == nil {
		r.Stage = "warming"
		deadline := time.Now().Add(15 * time.Second)
		for ctx.Err() == nil {
			sample(&r, users)
			notify(r)
			if r.RecentEdges == p.Edges() && r.Active == n && r.Publishing == p.Rooms*p.Publishers {
				break
			}
			if r.Failed > 0 || time.Now().After(deadline) {
				r.Error = "load did not reach the media target during warm-up"
				stop()
				break
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	}
	if ctx.Err() == nil {
		t.census(ctx, &r)
		if r.ServerActive != n {
			r.Error = "SFU census did not match the media target"
			stop()
		}
	}
	if ctx.Err() == nil {
		r.Stage = "holding"
		r.HoldAt = time.Now().UnixMilli()
		var held <-chan time.Time
		if t.finish == nil {
			hold := time.NewTimer(time.Duration(p.Seconds) * time.Second)
			defer hold.Stop()
			held = hold.C
		}
	running:
		for {
			sample(&r, users)
			notify(r)
			select {
			case <-ctx.Done():
				break running
			case <-t.finish:
				break running
			case <-held:
				break running
			case <-tick.C:
			}
		}
	}
	sample(&r, users)
	if ctx.Err() == nil {
		t.census(ctx, &r)
	}
	r.Stage = "draining"
	notify(r)
	switch {
	case parent.Err() != nil:
		r.Stage = "canceled"
	case ctx.Err() != nil:
		r.Stage = "failed"
		if r.Error == "" {
			r.Error = "load deadline exceeded"
		}
	case r.Failed > 0 || r.Active != n || r.ServerActive != n || r.RecentEdges != p.Edges() || r.Publishing != p.Publishers*p.Rooms:
		r.Stage = "failed"
		r.Error = "participant, publication or media counts did not match target"
	default:
		r.Stage = "passed"
	}
	return
}
