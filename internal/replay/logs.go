package replay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

// Selector uses half-open millisecond windows and exact SIDs. It stays local.
type Selector struct {
	Room, Peer string
	From, To   int64
}

type record struct {
	result.Row
	ID, Room, RoomID, ParticipantID, Msg string
	TS                                   json.RawMessage
	Reconnect                            bool
}

func (r *record) livekit() {
	if r.RoomID == "" || r.ParticipantID == "" || r.Msg == "" {
		return
	}
	r.Room = r.RoomID
	r.Row = result.Row{Origin: "log", Peer: r.ParticipantID}
	var seconds float64
	if json.Unmarshal(r.TS, &seconds) == nil && seconds > 0 {
		if seconds < 1e11 {
			seconds *= 1000
		}
		r.At = int64(seconds)
	} else {
		var s string
		if json.Unmarshal(r.TS, &s) == nil {
			if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
				r.At = ts.UnixMilli()
			}
		}
	}
	switch r.Msg {
	case "resuming RTC session":
		r.Kind = "resume_start"
	case "could not resume participant":
		r.Kind = "resume_failed"
	case "new client WS connected":
		if r.Reconnect {
			r.Kind = "ws_reconnect"
		}
	case "participant resumed":
		r.Kind = "participant_resumed"
	default:
		if strings.Contains(r.Msg, "full reconnect") {
			r.Kind = "full_reconnect"
		}
	}
}

func project(r result.Row, from int64) (Point, bool) {
	p := Point{Row: r}
	p.At -= from
	p.Join = ""
	p.Peer = ""
	p.Reason = ""
	p.Source = ""
	switch p.Origin {
	case "sfu", "client", "log", "webhook":
	default:
		return Point{}, false
	}
	switch r.Kind {
	case "sample", "networkTrace":
		if r.Source == "data" || r.Source == "signal" || r.Dir != "up" && r.Dir != "down" {
			return Point{}, false
		}
		if r.Kind == "networkTrace" {
			if json.Unmarshal([]byte(r.Reason), &p.Detail) != nil {
				return Point{}, false
			}
		}
	case "appState", "network", "quality", "rtcstats.onconnectionstatechange", "rtcstats.oniceconnectionstatechange":
		if !scenario.ValidMark(r.Reason) {
			return Point{}, false
		}
		p.Dir = ""
		p.Reason = r.Reason
	default:
		if !scenario.ValidMark(r.Kind) {
			return Point{}, false
		}
		p.Dir = ""
	}
	return p, true
}

// Logs converts observer journal rows and LiveKit JSON logs to a single trace.
// Original text is never forwarded, written to a plan or included in errors.
func Logs(sel Selector, readers ...io.Reader) (Trace, error) {
	if sel.Room == "" || sel.Peer == "" || sel.From <= 0 || sel.To <= sel.From || sel.To-sel.From > scenario.MaxDuration {
		return Trace{}, errors.New("logs require room and peer SIDs and a 1..300000 ms window")
	}
	t := Trace{Format: "lk-trace-v1", Duration: int(sel.To - sel.From)}
	joins := map[string]bool{}
	var rows []record
	for i, reader := range readers {
		sc := bufio.NewScanner(reader)
		sc.Buffer(make([]byte, 8192), 2<<20)
		for line := 1; sc.Scan(); line++ {
			if len(bytes.TrimSpace(sc.Bytes())) == 0 {
				continue
			}
			var r record
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				return Trace{}, fmt.Errorf("invalid JSON in input %d line %d", i+1, line)
			}
			r.livekit()
			if r.Room != sel.Room || r.At < sel.From || r.At >= sel.To || r.Kind == "" {
				continue
			}
			if r.Peer != sel.Peer && (r.Origin != "client" || r.Join == "") {
				continue
			}
			if r.Origin == "client" && r.Peer == sel.Peer && r.Join != "" {
				joins[r.Join] = true
			}
			if len(rows) >= 100000 {
				return Trace{}, errors.New("too many records; select a smaller time window")
			}
			rows = append(rows, r)
		}
		if err := sc.Err(); err != nil {
			return Trace{}, err
		}
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Peer != sel.Peer && !(r.Origin == "client" && joins[r.Join]) {
			continue
		}
		if r.ID != "" {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
		}
		if p, ok := project(r.Row, sel.From); ok {
			t.Rows = append(t.Rows, p)
		}
	}
	if len(t.Rows) == 0 {
		return Trace{}, errors.New("no matching participant observations in logs")
	}
	return t, nil
}

func FromRun(r *result.Run, peer string) (Trace, error) {
	if r.Truncated {
		return Trace{}, errors.New("incomplete trial telemetry")
	}
	if r.Quality[peer] == nil {
		return Trace{}, errors.New("select a participant from this trial")
	}
	t := Trace{Format: "lk-trace-v1", Duration: r.Plan.Duration}
	for _, e := range r.Rows {
		if e.Peer != peer || e.At < r.Start || e.At >= r.Start+int64(t.Duration) {
			continue
		}
		if p, ok := project(e, r.Start); ok {
			t.Rows = append(t.Rows, p)
		}
	}
	return t, nil
}
