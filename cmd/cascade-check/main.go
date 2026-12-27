// Command cascade-check measures a single logical call across independent SFUs.
// It runs only inside the disposable test stack and emits aggregate samples.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"

	"lk-network-lab/internal/traffic"
)

const room = "qa-cascade@"

type peer struct {
	conn   *sdk.Room
	joined int64
	first  atomic.Int64
	sid    string
}

type experiment struct {
	plan    traffic.Plan
	media   traffic.Pattern
	targets []traffic.Target
	peers   []atomic.Pointer[peer]
	links   []map[int]*edge

	decode                                       bool
	failed, invalid, subscribeErrors, reconnects atomic.Int32
	census                                       atomic.Pointer[map[string]server]
}

type server struct {
	Users, Publishers                 int
	RelayPublishers, RelaySubscribers int
	RelayTracks, ExtraTracks, Other   int
	At                                int64
}

type snapshot struct {
	At, JoinP95, FirstP95                        int64
	Joined, Active, Receivers, Sending           int
	Failed, Invalid, SubscribeErrors, Reconnects int32
	Routes                                       map[string]*route
	Rooms                                        map[string]string
	Servers                                      *map[string]server
}

func (e *experiment) prepare() {
	n := len(e.targets)
	e.peers = make([]atomic.Pointer[peer], e.plan.Peers)
	e.links = make([]map[int]*edge, e.plan.Peers)
	for i := range e.links {
		e.links[i] = make(map[int]*edge)
		for j := range e.plan.Publishers {
			if e.plan.Wants(i, j) {
				e.links[i][j] = &edge{route: regions[j%n] + ">" + regions[i%n], source: j}
			}
		}
	}
}

func (e *experiment) join(ctx context.Context, i int) error {
	n := len(e.targets)
	dst := i % n
	t := e.targets[dst]
	u := &peer{}
	started := time.Now()
	cb := sdk.NewRoomCallback()
	cb.OnReconnecting = func() { e.reconnects.Add(1) }
	lookup := func(p *sdk.RemoteTrackPublication, r *sdk.RemoteParticipant) (*edge, string) {
		src, sid, ok := resolve(r.Identity(), p.Name(), p.SID(), dst, n, e.plan.Publishers)
		if !ok {
			e.invalid.Add(1)
			return nil, ""
		}
		return e.links[i][src], sid
	}
	var subscribed sync.Map
	cb.OnTrackPublished = func(p *sdk.RemoteTrackPublication, r *sdk.RemoteParticipant) {
		link, _ := lookup(p, r)
		if link == nil {
			return
		}
		if _, loaded := subscribed.LoadOrStore(p.SID(), true); loaded {
			return
		}
		if err := p.SetSubscribed(true); err != nil {
			subscribed.Delete(p.SID())
			e.subscribeErrors.Add(1)
		}
	}
	cb.OnTrackSubscribed = func(tr *webrtc.TrackRemote, p *sdk.RemoteTrackPublication, r *sdk.RemoteParticipant) {
		link, sid := lookup(p, r)
		if link == nil || !strings.EqualFold(tr.Codec().MimeType, webrtc.MimeTypeVP8) {
			e.invalid.Add(1)
			return
		}
		physical := p.SID()
		go func() {
			// Mirror one existing subscription per ordered region pair. No
			// additional participants or server-side subscriptions are created.
			var tap *net.UDPConn
			if e.decode && i == n+dst && link.source < n {
				addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 26000 + n*link.source + dst}
				var err error
				tap, err = net.DialUDP("udp4", nil, addr)
				if err != nil {
					e.invalid.Add(1)
					return
				}
				defer tap.Close()
			}
			for {
				pkt, _, err := tr.ReadRTP()
				if err != nil {
					return
				}
				if len(pkt.Payload) == 0 {
					continue
				}
				if isFlush(pkt.Payload) {
					link.flush(physical)
					continue
				}
				now := time.Now()
				u.first.CompareAndSwap(0, max(1, now.Sub(started).Milliseconds()))
				link.packet(now.UnixMilli(), sid, physical, len(pkt.Payload), pkt.Marker)
				if tap != nil {
					// The local GStreamer caps use a fixed dynamic payload type.
					pkt.PayloadType = 96
					buf, err := pkt.Marshal()
					if err != nil {
						e.invalid.Add(1)
						continue
					}
					if _, err := tap.Write(buf); err != nil {
						e.invalid.Add(1)
					}
				}
			}
		}()
	}
	info := sdk.ConnectInfo{APIKey: t.Key, APISecret: t.Secret, RoomName: room + regions[dst], ParticipantIdentity: identity(i)}
	conn, err := sdk.ConnectToRoom(t.URL, info, cb, sdk.WithConnectTimeout(12*time.Second), sdk.WithAutoSubscribe(false))
	if err != nil {
		return err
	}
	u.joined = time.Since(started).Milliseconds()
	u.conn = conn
	for _, r := range conn.GetRemoteParticipants() {
		for _, pub := range r.TrackPublications() {
			if p, ok := pub.(*sdk.RemoteTrackPublication); ok {
				cb.OnTrackPublished(p, r)
			}
		}
	}
	if i < e.plan.Publishers {
		err = traffic.Publish(ctx, conn, e.media, func() {
			for _, p := range conn.LocalParticipant.TrackPublications() {
				u.sid = p.SID()
			}
		})
		if err != nil || u.sid == "" {
			conn.Disconnect()
			return errors.New("missing local publication")
		}
	}
	e.peers[i].Store(u)
	return nil
}

func (e *experiment) poll(ctx context.Context) {
	clients := make([]*sdk.RoomServiceClient, len(e.targets))
	for i, t := range e.targets {
		clients[i] = t.Service()
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		rows := map[string]server{}
		for i, client := range clients {
			region := regions[i]
			deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
			resp, err := client.ListParticipants(deadline, &livekit.ListParticipantsRequest{Room: room + region})
			cancel()
			if err != nil {
				continue
			}
			s := server{At: time.Now().UnixMilli()}
			visible := map[string]bool{}
			for _, p := range resp.Participants {
				if p.State != livekit.ParticipantInfo_ACTIVE {
					continue
				}
				switch {
				case strings.HasPrefix(p.Identity, "qa-"):
					s.Users++
					if len(p.Tracks) > 0 {
						s.Publishers++
					}
				case strings.HasPrefix(p.Identity, "fanout-sub:"):
					s.RelaySubscribers++
				case strings.HasPrefix(p.Identity, "fanout-pub:"):
					s.RelayPublishers++
					for _, tr := range p.Tracks {
						_, sid, ok := resolve(p.Identity, tr.Name, tr.Sid, i, len(clients), e.plan.Publishers)
						if !ok {
							s.Other++
							continue
						}
						if visible[sid] {
							s.ExtraTracks++
						}
						visible[sid] = true
						s.RelayTracks++
					}
				default:
					s.Other++
				}
			}
			rows[region] = s
		}
		e.census.Store(&rows)
	}
}

func p95(a []int64) int64 {
	if len(a) == 0 {
		return 0
	}
	slices.Sort(a)
	return a[(len(a)*95+99)/100-1]
}

func (e *experiment) sample() snapshot {
	s := snapshot{At: time.Now().UnixMilli(), Routes: map[string]*route{}, Rooms: map[string]string{},
		Servers: e.census.Load(), Failed: e.failed.Load(), Invalid: e.invalid.Load(),
		SubscribeErrors: e.subscribeErrors.Load(), Reconnects: e.reconnects.Load()}
	var joins, firsts []int64
	for i := range e.peers {
		if u := e.peers[i].Load(); u != nil {
			s.Joined++
			joins = append(joins, u.joined)
			if first := u.first.Load(); first != 0 {
				s.Receivers++
				firsts = append(firsts, first)
			}
			if u.sid != "" {
				s.Sending++
			}
			if u.conn.ConnectionState() == sdk.ConnectionStateConnected {
				s.Active++
			}
			s.Rooms[regions[i%len(e.targets)]] = u.conn.SID()
		}
		for _, link := range e.links[i] {
			r := s.Routes[link.route]
			if r == nil {
				r = &route{}
				s.Routes[link.route] = r
			}
			var sid string
			if src := e.peers[link.source].Load(); src != nil {
				sid = src.sid
			}
			link.add(r, s.At, sid)
		}
	}
	s.JoinP95, s.FirstP95 = p95(joins), p95(firsts)
	return s
}

func (e *experiment) run(ctx context.Context) {
	e.prepare()
	var group sync.WaitGroup
	group.Go(func() { e.poll(ctx) })
	group.Go(func() {
		ticker := time.NewTicker(time.Second / time.Duration(e.plan.Rate))
		defer ticker.Stop()
		for i := range e.plan.Peers {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				group.Go(func() {
					if e.join(ctx, i) != nil {
						e.failed.Add(1)
					}
				})
			}
		}
	})
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	enc := json.NewEncoder(os.Stdout)
	for {
		select {
		case <-ctx.Done():
			group.Wait()
			for i := range e.peers {
				if u := e.peers[i].Load(); u != nil {
					group.Go(func() { u.conn.Disconnect() })
				}
			}
			group.Wait()
			return
		case <-ticker.C:
			if err := enc.Encode(e.sample()); err != nil {
				return
			}
		}
	}
}

func main() {
	e := experiment{plan: traffic.Plan{Rooms: 1, Seconds: 40}}
	n := flag.Int("regions", 3, "number of physical rooms")
	ivf := flag.String("ivf", "qa.ivf", "VP8 input")
	flag.IntVar(&e.plan.Peers, "peers", 12, "total participants")
	flag.IntVar(&e.plan.Publishers, "publishers", 6, "video publishers")
	flag.IntVar(&e.plan.Subscriptions, "subscriptions", 5, "tracks per receiver")
	flag.IntVar(&e.plan.Rate, "rate", 12, "joins per second")
	flag.BoolVar(&e.decode, "decode", false, "mirror a 3x3 sample to loopback VP8 decoders")
	flag.Parse()
	if e.decode && (*n != 3 || e.plan.Publishers < 6 || e.plan.Subscriptions != e.plan.Publishers-1) {
		fmt.Fprintln(os.Stderr, "decoding needs three regions, at least six publishers and a full publisher grid")
		os.Exit(2)
	}
	if *n < 1 || *n > len(regions) || e.plan.Validate() != nil || e.plan.Publishers <= e.plan.Subscriptions || e.plan.Publishers < *n {
		fmt.Fprintln(os.Stderr, "invalid call dimensions")
		os.Exit(2)
	}
	for _, r := range regions[:*n] {
		env := "LIVEKIT_" + strings.ToUpper(r)
		t := traffic.Target{URL: os.Getenv(env + "_URL"), Key: os.Getenv(env + "_API_KEY"), Secret: os.Getenv(env + "_API_SECRET")}
		if t.URL == "" || t.Key == "" || t.Secret == "" {
			os.Exit(2)
		}
		e.targets = append(e.targets, t)
	}
	media, err := traffic.Load(*ivf)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	e.media = media
	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	ctx, cancel := context.WithTimeout(context.Background(), 390*time.Second)
	defer cancel()
	go func() {
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		cancel()
	}()
	e.run(ctx)
}
