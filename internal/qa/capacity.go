package qa

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"lk-network-lab/internal/traffic"
)

// Resource snapshots are local to the QA host. A separate worker may run on
// another machine, in which case its HTTP progress is the source of truth.
type usage struct {
	MiB   int64   `json:"memoryMiB"`
	Cores float64 `json:"cpuCores"`
}
type point struct {
	At         int64            `json:"atMs"`
	Stage      string           `json:"stage"`
	Active     int              `json:"active"`
	Server     int              `json:"serverActive"`
	Edges      int              `json:"recentEdges"`
	Receivers  int              `json:"receivers"`
	Failed     int              `json:"failed"`
	Bytes      int64            `json:"bytes"`
	Packets    int64            `json:"packets"`
	Kbps       int64            `json:"receivedKbps"`
	Reconnects int              `json:"reconnects"`
	Available  int64            `json:"availableMiB,omitempty"`
	Services   map[string]usage `json:"services,omitempty"`
}
type sampling struct {
	base     string
	counters map[string]int64
	interval int64
	last     time.Time
	history  []point
}

func newSampling(p traffic.Plan) *sampling {
	s := &sampling{counters: map[string]int64{}, interval: int64(1000 * max(1, (p.Seconds+p.Peers*p.Rooms/p.Rate+599)/600))}
	if runtime.GOOS == "linux" {
		group, _ := os.ReadFile("/proc/self/cgroup")
		for _, line := range strings.Split(string(group), "\n") {
			if path, ok := strings.CutPrefix(line, "0::/"); ok && filepath.IsLocal(path) && filepath.Base(path) == "lkq-portal.service" {
				s.base = filepath.Join("/sys/fs/cgroup", filepath.Dir(path))
			}
		}
	}
	return s
}
func numberField(file, field string) int64 {
	d, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	words := strings.Fields(string(d))
	for n, w := range words {
		if field == "" || field == w && n+1 < len(words) {
			if field != "" {
				w = words[n+1]
			}
			v, _ := strconv.ParseInt(w, 10, 64)
			return max(0, v)
		}
	}
	return 0
}
func (s *sampling) add(start int64, r traffic.Report) {
	now := time.Now()
	elapsed := now.Sub(s.last)
	p := point{At: now.UnixMilli() - start, Stage: r.Stage, Active: r.Active, Server: r.ServerActive, Receivers: r.Receivers, Failed: r.Failed, Edges: r.RecentEdges, Packets: r.Packets, Bytes: r.Bytes, Reconnects: r.Reconnects}
	if len(s.history) > 0 {
		old := s.history[len(s.history)-1]
		if elapsed.Milliseconds() < s.interval && old.Stage == r.Stage {
			return
		}
		if elapsed.Milliseconds() > 0 {
			p.Kbps = max(0, (r.Bytes-old.Bytes)*8/elapsed.Milliseconds())
		}
	}
	if s.base != "" {
		p.Available = numberField("/proc/meminfo", "MemAvailable:") / 1024
		p.Services = map[string]usage{}
		for _, name := range []string{"worker", "sfu", "collector", "ch", "portal", "device"} {
			path := filepath.Join(s.base, "lkq-"+name+".service")
			memory := numberField(filepath.Join(path, "memory.current"), "")
			if memory == 0 {
				continue
			}
			cpu := numberField(filepath.Join(path, "cpu.stat"), "usage_usec")
			value := usage{MiB: memory >> 20}
			if last := s.counters[name]; last > 0 && cpu >= last && elapsed >= 100*time.Millisecond {
				value.Cores = float64((cpu-last)*1000/elapsed.Microseconds()) / 1000
			}
			s.counters[name] = cpu
			p.Services[name] = value
		}
	}
	s.last = now
	s.history = append(s.history, p)
}

// Reconcile each room separately. A busy room cannot make up for a silent
// room. QA sessions with background users can include additional humans.
func reconcileRooms(r *traffic.Report, rows []traffic.RoomReport, partial bool) {
	r.ObserverPeers = 0
	r.ObserverRooms = 0
	r.ObserverPartial = partial
	r.Observed = nil
	seen := map[string]bool{}
	for _, row := range rows {
		if !slices.Contains(r.Rooms, row.Room) || seen[row.Room] {
			continue
		}
		seen[row.Room] = true
		r.Observed = append(r.Observed, row)
		r.ObserverPeers += row.Peers
		if row.Origin == "sfu" && row.Up > 0 && row.Down > 0 && row.Peers >= r.Plan.Peers && (r.Plan.Room != "" || row.Peers == r.Plan.Peers) {
			r.ObserverRooms++
		}
	}
}
