// Package network emulates duplex links in the path of real TURN relay packets.
// No system interface or host routing table is modified.
package network

import (
	"container/heap"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"lk-network-lab/internal/scenario"
)

type Counters struct {
	Scheduled  int64 `json:"scheduledBytes,omitempty"`
	Exhausted  int64 `json:"exhausted,omitempty"`
	Packets    int64 `json:"packets"`
	Bytes      int64 `json:"bytes"`
	Lost       int64 `json:"lost"`
	Blocked    int64 `json:"blocked"`
	Overflow   int64 `json:"overflow"`
	Duplicated int64 `json:"duplicated"`
	Reordered  int64 `json:"reordered"`
}
type Snapshot struct {
	Links map[string]Counters `json:"links"`
	Peers map[string]Counters `json:"peers"`
}

type lane struct {
	profile   scenario.Profile
	random    *rand.Rand
	next      time.Time
	origin    time.Time
	used      int64
	burstLeft int
	count     Counters
}

func (l *lane) change(p scenario.Profile) { l.changeAt(p, time.Now()) }
func (l *lane) changeAt(p scenario.Profile, now time.Time) {
	l.origin = now
	l.used = 0
	if p.Block || p.Rate != l.profile.Rate {
		l.next = time.Time{}
	}
	l.profile = p
	l.burstLeft = 0
}

func (l *lane) chance(pct float64) bool { return pct > 0 && l.random.Float64()*100 < pct }

func (l *lane) drop() bool {
	if l.burstLeft > 0 {
		l.burstLeft--
		return true
	}
	n := max(l.profile.Burst, 1)
	p := l.profile.Loss
	// Fixed-size bursts separated by a geometric number of good packets.
	if l.chance(100 * p / (float64(n)*(100-p) + p)) {
		l.burstLeft = n - 1
		return true
	}
	return false
}

const maxPending = 16384
const ms = time.Millisecond

func (l *lane) departure(now time.Time, size int) (time.Time, bool) {
	p := l.profile
	l.count.Packets++
	l.count.Bytes += int64(size)
	if p.Block {
		l.count.Blocked++
		return now, false
	}
	if l.drop() {
		l.count.Lost++
		return now, false
	}
	if p.Opportunities != nil {
		at, ok := l.reserve(now, size)
		if !ok {
			return now, false
		}
		now = at
	}
	if p.Rate > 0 {
		maxQueue := time.Duration(p.Queue) * ms
		if maxQueue == 0 {
			maxQueue = 250 * ms
		}
		if l.next.Sub(now) > maxQueue {
			l.count.Overflow++
			return now, false
		}
		if l.next.After(now) {
			now = l.next
		}
		now = now.Add(time.Duration(size) * 8 * ms / time.Duration(p.Rate))
		l.next = now
	}
	d := float64(p.Delay)
	if p.Jitter > 0 {
		d += l.random.NormFloat64() * float64(p.Jitter)
	}
	if l.chance(p.Reorder) {
		d += float64(max(30, p.Delay))
		l.count.Reordered++
	}
	return now.Add(time.Duration(max(0, d) * float64(ms))), true
}

type packet struct {
	at         time.Time
	seq        uint64
	peer       string
	dir        string
	generation uint64
	path       []string
	size       int
	deliver    func()
}
type queue []packet

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	return q[i].at.Before(q[j].at) || q[i].at.Equal(q[j].at) && q[i].seq < q[j].seq
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(packet)) }
func (q *queue) Pop() any {
	a := *q
	n := len(a) - 1
	x := a[n]
	a[n] = packet{}
	*q = a[:n]
	return x
}

type Fabric struct {
	mu         sync.Mutex
	lanes      map[string]*lane
	paths      map[string][]string
	signals    map[string]bool
	generation map[string]uint64
	counts     map[string]Counters
	q          queue
	sequence   uint64
	closed     bool
	wake       chan struct{}
	done       chan struct{}
}

func New(p scenario.Plan) *Fabric {
	f := &Fabric{lanes: map[string]*lane{}, paths: map[string][]string{}, signals: map[string]bool{}, generation: map[string]uint64{}, counts: map[string]Counters{}, wake: make(chan struct{}, 1), done: make(chan struct{})}
	for _, c := range p.Peers {
		f.paths[c.ID] = slices.Clone(c.Path)
	}
	for _, l := range p.Links {
		f.signals[l.ID] = false
		for _, dir := range []string{"up", "down"} {
			id := l.ID + "/" + dir
			h := fnv.New64a()
			h.Write([]byte(id))
			f.lanes[id] = &lane{random: rand.New(rand.NewPCG(uint64(p.Seed), h.Sum64()))}
		}
	}
	go f.loop()
	return f
}

// Start applies initial profiles only after all clients have received media.
func (f *Fabric) Start(p scenario.Plan) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counts = map[string]Counters{}
	now := time.Now()
	for _, l := range p.Links {
		for dir, profile := range map[string]scenario.Profile{"up": l.Up, "down": l.Down} {
			lane := f.lanes[l.ID+"/"+dir]
			lane.count = Counters{}
			lane.changeAt(profile, now)
		}
		f.signals[l.ID] = l.Signal
	}
}

func (f *Fabric) Apply(c scenario.Change) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.Link != "" {
		now := time.Now()
		for dir, p := range map[string]*scenario.Profile{"up": c.Up, "down": c.Down} {
			if p == nil {
				continue
			}
			f.lanes[c.Link+"/"+dir].changeAt(*p, now)
			if p.Block {
				for peer, path := range f.paths {
					if slices.Contains(path, c.Link) {
						f.generation[peer+"/"+dir]++
					}
				}
			}
		}
		if c.Signal != nil {
			f.signals[c.Link] = *c.Signal
		}
	} else if c.Path != nil || c.Rebind {
		for _, dir := range []string{"up", "down"} {
			f.generation[c.Peer+"/"+dir]++
		}
		if c.Path != nil {
			f.paths[c.Peer] = slices.Clone(c.Path)
		}
	}
}

// RestoreLink drops queued packets from the expired QA condition. Counters
// survive restoration so the report includes the condition's final totals.
func (f *Fabric) RestoreLink(link string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals[link] = false
	for _, dir := range []string{"up", "down"} {
		l := f.lanes[link+"/"+dir]
		l.change(scenario.Profile{})
		l.next = time.Time{}
	}
	f.q = slices.DeleteFunc(f.q, func(p packet) bool { return slices.Contains(f.paths[p.peer], link) })
	heap.Init(&f.q)
}

// ResetPeer retires one reused QA slot without disturbing its shared branch.
func (f *Fabric) ResetPeer(peer, link string, path []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[peer] = slices.Clone(path)
	f.signals[link] = false
	for _, dir := range []string{"up", "down"} {
		k := peer + "/" + dir
		f.generation[k]++
		delete(f.counts, k)
		l := f.lanes[link+"/"+dir]
		l.change(scenario.Profile{})
		l.next = time.Time{}
		l.count = Counters{}
	}
	f.q = slices.DeleteFunc(f.q, func(p packet) bool { return p.peer == peer })
	heap.Init(&f.q)
}

func (f *Fabric) SignalBlocked(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.paths[id] {
		if f.signals[l] {
			return true
		}
	}
	return f.closed
}

func (f *Fabric) Send(peer, dir string, size int, deliver func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	key := peer + "/" + dir
	path := f.paths[peer]
	if dir == "down" {
		path = slices.Clone(path)
		slices.Reverse(path)
	}
	p := packet{at: time.Now(), peer: peer, dir: dir, path: path, generation: f.generation[key], size: size, deliver: deliver}
	c := f.counts[key]
	c.Packets++
	c.Bytes += int64(size)
	f.counts[key] = c
	f.hop(p)
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *Fabric) hop(p packet) {
	id := p.path[0] + "/" + p.dir
	l := f.lanes[id]
	p.path = p.path[1:]
	if len(f.q) >= maxPending {
		l.count.Overflow++
		return
	}
	at, ok := l.departure(p.at, p.size)
	if !ok {
		return
	}
	p.at = at
	f.sequence++
	p.seq = f.sequence
	heap.Push(&f.q, p)
	if l.chance(l.profile.Duplicate) && len(f.q) < maxPending {
		l.count.Duplicated++
		f.sequence++
		p.seq = f.sequence
		p.at = p.at.Add(ms)
		heap.Push(&f.q, p)
	}
}

func (f *Fabric) loop() {
	defer close(f.done)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		f.mu.Lock()
		if f.closed {
			f.q = nil
			f.mu.Unlock()
			return
		}
		if len(f.q) == 0 {
			f.mu.Unlock()
			<-f.wake
			continue
		}
		wait := time.Until(f.q[0].at)
		if wait > 0 {
			f.mu.Unlock()
			timer.Reset(wait)
			select {
			case <-timer.C:
			case <-f.wake:
				timer.Stop()
			}
			continue
		}
		p := heap.Pop(&f.q).(packet)
		key := p.peer + "/" + p.dir
		if p.generation != f.generation[key] {
			f.mu.Unlock()
			continue
		}
		if len(p.path) > 0 {
			f.hop(p)
			f.mu.Unlock()
			continue
		}
		f.mu.Unlock()
		p.deliver()
	}
}

func (f *Fabric) Snapshot(reset bool) Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := Snapshot{Links: map[string]Counters{}, Peers: map[string]Counters{}}
	for id, l := range f.lanes {
		s.Links[id] = l.count
		if reset {
			l.count = Counters{}
		}
	}
	for id, c := range f.counts {
		s.Peers[id] = c
	}
	if reset {
		f.counts = map[string]Counters{}
	}
	return s
}
func (f *Fabric) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
	<-f.done
}
