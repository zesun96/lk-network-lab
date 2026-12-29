// Package cases stores reproducible network experiments and their measured outcomes.
package cases

import (
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

type Draft struct {
	Title     string        `json:"title"`
	Focus     string        `json:"focus"`
	Metric    string        `json:"metric"`
	Threshold int64         `json:"threshold"`
	Plan      scenario.Plan `json:"scenario"`
}

func (d Draft) Validate() error {
	if strings.TrimSpace(d.Title) == "" || utf8.RuneCountInString(d.Title) > 80 || strings.IndexFunc(d.Title, unicode.IsControl) >= 0 {
		return errors.New("expected a case title of 1..80 characters")
	}
	if err := d.Plan.Validate(); err != nil {
		return err
	}
	maxAllowed := map[string]int64{"gapMs": int64(d.Plan.Duration), "reconnects": 1000, "recoveryMs": int64(d.Plan.Duration), "notFlowing": 1, "nacks": 1e9, "rttMs": 60000}
	if d.Threshold < 1 || d.Threshold > maxAllowed[d.Metric] {
		return errors.New("invalid metric or threshold")
	}
	for _, p := range d.Plan.Peers {
		if p.ID == d.Focus && p.Role != "publisher" {
			return nil
		}
	}
	return errors.New("select a receiving participant")
}

type Trial struct {
	Job      string `json:"job"`
	Attempt  int    `json:"attempt"`
	At       int64  `json:"at"`
	Build    string `json:"build"`
	Revision string `json:"revision,omitempty"`
	Run      string `json:"run,omitempty"`
	SDK      string `json:"sdk,omitempty"`
	Browser  string `json:"browser,omitempty"`
	Verdict  string `json:"verdict"`
	Reason   string `json:"reason,omitempty"`
	Value    int64  `json:"value"`
	Flowing  bool   `json:"flowing"`
}

// Evaluate is deliberately conservative. No negative finding is reported for
// partial measurements, a failed injection or a missing final recovery.
func (d Draft) Evaluate(t Trial, r *result.Run) Trial {
	t.Run, t.SDK, t.Browser = r.ID, r.JS, r.Browser
	t.Verdict = "insufficient"
	if r.Fingerprint != d.Plan.Fingerprint() || r.Plan.Fingerprint() != r.Fingerprint || r.Build != t.Build || r.Revision != t.Revision {
		t.Reason = "mismatch"
		return t
	}
	if r.Truncated || len(r.Windows) == 0 || r.End <= r.Start || r.Windows[len(r.Windows)-1].At < r.Plan.Duration-1250 {
		t.Reason = "incomplete"
		return t
	}
	if len(r.Applied) != len(r.Plan.Timeline) {
		t.Reason = "injection"
		return t
	}
	for i, a := range r.Applied {
		if a.Index != i || a.Applied < r.Plan.Timeline[i].At-100 || a.Applied > r.Plan.Timeline[i].At+1000 {
			t.Reason = "injection"
			return t
		}
	}
	q := r.Quality[d.Focus]
	if q == nil || q.Samples == 0 || q.Frames < 2 {
		t.Reason = "missingMedia"
		return t
	}
	t.Flowing = q.Flowing
	switch d.Metric {
	case "gapMs":
		t.Value = q.MaxFrameGap
	case "reconnects":
		t.Value = int64(q.Reconnects)
	case "recoveryMs":
		if q.Reconnects > q.Recovered {
			t.Reason = "unrecovered"
			return t
		}
		t.Value = q.RecoveryMs
	case "notFlowing":
		if !q.Flowing {
			t.Value = 1
		}
	case "nacks":
		t.Value = q.Nacks
	case "rttMs":
		if q.RTT <= 0 {
			t.Reason = "missingRtt"
			return t
		}
		t.Value = int64(math.Floor(q.RTT))
	default:
		t.Reason = "mismatch"
		return t
	}
	switch {
	case t.Value >= d.Threshold:
		t.Verdict = "reproduced"
	case !q.Flowing || q.Recovered < q.Reconnects:
		t.Reason = "unrecovered"
	default:
		t.Verdict = "clear"
	}
	return t
}

type Comparison struct {
	Running      int    `json:"running"`
	Build        string `json:"build"`
	Revision     string `json:"revision,omitempty"`
	SDK          string `json:"sdk,omitempty"`
	Browser      string `json:"browser,omitempty"`
	Reproduced   int    `json:"reproduced"`
	Clear        int    `json:"clear"`
	Insufficient int    `json:"insufficient"`
	Failed       int    `json:"failed"`
	Cancelled    int    `json:"cancelled"`
}

func Compare(trials []Trial) []Comparison {
	groups := map[[4]string]int{}
	list := []Comparison{}
	for _, v := range trials {
		k := [4]string{v.Build, v.Revision, v.SDK, v.Browser}
		i, ok := groups[k]
		if !ok {
			i = len(list)
			groups[k] = i
			list = append(list, Comparison{Build: v.Build, Revision: v.Revision, SDK: v.SDK, Browser: v.Browser})
		}
		c := &list[i]
		switch v.Verdict {
		case "running":
			c.Running++
		case "reproduced":
			c.Reproduced++
		case "clear":
			c.Clear++
		case "failed":
			c.Failed++
		case "cancelled":
			c.Cancelled++
		default:
			c.Insufficient++
		}
	}
	return list
}
