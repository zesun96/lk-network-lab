// Package traffic generates synthetic VP8 subscriptions on a configured QA SFU.
package traffic

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/livekit/protocol/livekit"
	sdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"lk-network-lab/internal/scenario"
)

type Target struct{ URL, Key, Secret string }

func (t Target) Service() *sdk.RoomServiceClient {
	return sdk.NewRoomServiceClient(t.URL, t.Key, t.Secret)
}

type Plan struct {
	Rooms         int    `json:"rooms"`
	Peers         int    `json:"peers"`
	Publishers    int    `json:"publishers"`
	Subscriptions int    `json:"subscriptions"`
	Rate          int    `json:"rate"`
	Seconds       int    `json:"seconds"`
	Room          string `json:"room,omitempty"`
}

func (p Plan) Validate() error {
	if p.Rooms < 1 || p.Rooms > 300 || p.Peers < 2 || p.Peers > 300 || p.Rooms*p.Peers > 600 || p.Publishers < 1 || p.Publishers > p.Peers || p.Subscriptions < 1 || p.Subscriptions > 16 || p.Subscriptions > p.Publishers || p.Rate < 1 || p.Rate > 30 || p.Seconds < 5 || p.Seconds > 3600 {
		return errors.New("use 1-300 rooms, 2-300 peers, up to 600 total, 1-16 subscriptions within publisher count, 1-30 joins/s and 5-3600 s")
	}
	if p.Room != "" && (p.Rooms != 1 || !strings.HasPrefix(p.Room, "qa-") || !scenario.ValidID(p.Room)) {
		return errors.New("background traffic requires one QA room")
	}
	if p.Edges() > 4800 {
		return errors.New("limit the total to 4800 video subscriptions")
	}
	return nil
}
func (p Plan) Edges() int {
	return p.Rooms * ((p.Peers-p.Publishers)*p.Subscriptions + p.Publishers*min(p.Publishers-1, p.Subscriptions))
}

// Rotate sources across subscribers so a grid does not always hit the same sender.
func (p Plan) Wants(peer, sender int) bool {
	if peer == sender || sender < 0 || sender >= p.Publishers {
		return false
	}
	for offset := 1; offset <= p.Subscriptions; offset++ {
		if (peer+offset)%p.Publishers == sender {
			return true
		}
	}
	return false
}

type Pattern struct {
	Frames        [][]byte
	Width, Height int
	Interval      time.Duration
}

func Load(path string) (Pattern, error) {
	var p Pattern
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if len(b) < 32 || len(b) > 8<<20 || string(b[:4]) != "DKIF" || string(b[8:12]) != "VP80" || binary.LittleEndian.Uint16(b[6:8]) != 32 {
		return p, errors.New("need a VP8 IVF file up to 8 MiB")
	}
	u := binary.LittleEndian
	p.Width = int(u.Uint16(b[12:]))
	p.Height = int(u.Uint16(b[14:]))
	rate, scale := u.Uint32(b[16:]), u.Uint32(b[20:])
	if rate == 0 || scale == 0 {
		return p, errors.New("invalid IVF rate")
	}
	p.Interval = time.Second * time.Duration(scale) / time.Duration(rate)
	if p.Interval < time.Second/30 || p.Interval > time.Second || p.Width == 0 || p.Height == 0 {
		return p, errors.New("unsupported IVF geometry or frame rate")
	}
	for b = b[32:]; len(b) > 0; {
		if len(b) < 12 {
			return p, errors.New("incomplete IVF header")
		}
		n := int(u.Uint32(b))
		b = b[12:]
		if n < 1 || n > len(b) || len(p.Frames) >= 1800 {
			return p, errors.New("invalid IVF frame")
		}
		p.Frames = append(p.Frames, b[:n:n])
		b = b[n:]
	}
	if len(p.Frames) == 0 || p.Frames[0][0]&1 != 0 {
		return p, errors.New("IVF must start with a VP8 keyframe")
	}
	return p, nil
}

type RoomReport struct {
	Room    string `json:"room"`
	Name    string `json:"name"`
	Origin  string `json:"origin"`
	Peers   int    `json:"peers"`
	Up      int64  `json:"up"`
	Down    int64  `json:"down"`
	RTX     int64  `json:"rtx"`
	Nacks   int64  `json:"nacks"`
	Samples int64  `json:"samples"`
}
type Report struct {
	Released        bool         `json:"released,omitempty"`
	Observed        []RoomReport `json:"observed,omitempty"`
	ID              string       `json:"id"`
	Plan            Plan         `json:"plan"`
	Stage           string       `json:"stage"`
	Start           int64        `json:"start"`
	End             int64        `json:"end,omitempty"`
	HoldAt          int64        `json:"holdAt,omitempty"`
	Error           string       `json:"error,omitempty"`
	Joined          int          `json:"joined"`
	Active          int          `json:"active"`
	ServerActive    int          `json:"serverActive"`
	RoomCount       int          `json:"roomCount"`
	Publishing      int          `json:"publishing"`
	Receivers       int          `json:"receivers"`
	Edges           int          `json:"edges"`
	RecentEdges     int          `json:"recentEdges"`
	Packets         int64        `json:"packets"`
	Bytes           int64        `json:"bytes"`
	Failed          int          `json:"failed"`
	Reconnects      int          `json:"reconnects"`
	P50             int64        `json:"joinP50Ms"`
	P95             int64        `json:"joinP95Ms"`
	FirstRTP        int64        `json:"firstRtpP95Ms"`
	Rooms           []string     `json:"roomSids,omitempty"`
	ObserverPeers   int          `json:"observerPeers"`
	ObserverRooms   int          `json:"observerRooms"`
	ObserverPartial bool         `json:"observerPartial"`
}
type stream struct{ at atomic.Int64 }
type peer struct {
	room           *sdk.Room
	published      bool
	start          time.Time
	joined         int64
	first          atomic.Int64
	packets, bytes atomic.Int64
	reconnects     atomic.Int32
	mu             sync.Mutex
	streams        map[string]*stream
}
type Test struct {
	// With multiple workers the controller starts a common hold after every worker is ready.
	finish  <-chan struct{}
	Run     string
	Target  Target
	Pattern Pattern
	Plan    Plan
	// A shard owns a contiguous, disjoint range of room indices.
	Offset int
}

func (t Test) room(i int) string {
	if t.Plan.Room != "" {
		return t.Plan.Room
	}
	return fmt.Sprintf("load-%s-%03d", t.Run, t.Offset+i/t.Plan.Peers)
}
func (t Test) Identity(i int) string { return fmt.Sprintf("bot-%s-%d", t.Run, t.Offset*t.Plan.Peers+i) }
func (t Test) connect(ctx context.Context, i int, u *peer) error {
	p := t.Plan
	u.start = time.Now()
	cb := sdk.NewRoomCallback()
	cb.OnReconnecting = func() { u.reconnects.Add(1) }
	cb.OnTrackSubscribed = func(tr *webrtc.TrackRemote, _ *sdk.RemoteTrackPublication, r *sdk.RemoteParticipant) {
		id := r.Identity()
		go func() {
			var s *stream
			for {
				packet, _, e := tr.ReadRTP()
				if e != nil {
					return
				}
				if s == nil {
					u.first.CompareAndSwap(0, max(1, time.Since(u.start).Milliseconds()))
					u.mu.Lock()
					s = u.streams[id]
					if s == nil {
						s = &stream{}
						u.streams[id] = s
					}
					u.mu.Unlock()
				}
				s.at.Store(time.Now().UnixMilli())
				u.bytes.Add(int64(len(packet.Payload)))
				u.packets.Add(1)
			}
		}()
	}
	selectTrack := func(pub *sdk.RemoteTrackPublication, r *sdk.RemoteParticipant) {
		prefix := "bot-" + t.Run + "-"
		if !strings.HasPrefix(r.Identity(), prefix) {
			return
		}
		src, err := strconv.Atoi(strings.TrimPrefix(r.Identity(), prefix))
		if err == nil && src/p.Peers == t.Offset+i/p.Peers && p.Wants(i%p.Peers, src%p.Peers) {
			_ = pub.SetSubscribed(true)
		}
	}
	cb.OnTrackPublished = selectTrack
	info := sdk.ConnectInfo{APIKey: t.Target.Key, APISecret: t.Target.Secret, RoomName: t.room(i), ParticipantIdentity: t.Identity(i)}
	room, err := sdk.ConnectToRoom(t.Target.URL, info, cb, sdk.WithConnectTimeout(12*time.Second), sdk.WithAutoSubscribe(false))
	if err != nil {
		return errors.New("join failed")
	}
	u.room = room
	u.joined = time.Since(u.start).Milliseconds()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, r := range room.GetRemoteParticipants() {
		for _, pub := range r.TrackPublications() {
			if v, ok := pub.(*sdk.RemoteTrackPublication); ok {
				selectTrack(v, r)
			}
		}
	}
	if i%p.Peers >= p.Publishers {
		return nil
	}
	return Publish(ctx, room, t.Pattern, func() { u.published = true })
}

func Publish(ctx context.Context, r *sdk.Room, p Pattern, ready func()) error {
	tr, err := sdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000})
	if err != nil {
		return err
	}
	_, err = r.LocalParticipant.PublishTrack(tr, &sdk.TrackPublicationOptions{Name: "QA test video", Source: livekit.TrackSource_CAMERA, VideoWidth: p.Width, VideoHeight: p.Height})
	if err != nil {
		return errors.New("publish failed")
	}
	ready()
	go func() {
		ticker := time.NewTicker(p.Interval)
		defer ticker.Stop()
		for n := 0; ; n++ {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := tr.WriteSample(media.Sample{Data: p.Frames[n%len(p.Frames)], Duration: p.Interval}, nil); err != nil {
					return
				}
			}
		}
	}()
	return nil
}
func percentile(values []int64, p int) int64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return values[(len(values)*p+99)/100-1]
}
func (t Test) census(ctx context.Context, r *Report) {
	client := t.Target.Service()
	r.ServerActive = 0
	r.RoomCount = 0
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for i := 0; i < t.Plan.Rooms; i++ {
		res, err := client.ListParticipants(ctx, &livekit.ListParticipantsRequest{Room: t.room(i * t.Plan.Peers)})
		if err != nil {
			r.ServerActive = -1
			return
		}
		r.RoomCount++
		for _, p := range res.Participants {
			if p.State == livekit.ParticipantInfo_ACTIVE && strings.HasPrefix(p.Identity, "bot-"+t.Run+"-") {
				r.ServerActive++
			}
		}
	}
}
func sample(r *Report, users []*peer) {
	var joins, frames []int64
	r.Active = 0
	r.Receivers = 0
	r.Edges = 0
	r.RecentEdges = 0
	r.Packets = 0
	r.Bytes = 0
	r.Reconnects = 0
	r.Publishing = 0
	now := time.Now().UnixMilli()
	seen := map[string]bool{}
	for _, u := range users {
		if u == nil || u.room == nil {
			continue
		}
		joins = append(joins, u.joined)
		if u.published {
			r.Publishing++
		}
		seen[u.room.SID()] = true
		if u.room.ConnectionState() == sdk.ConnectionStateConnected {
			r.Active++
		}
		if first := u.first.Load(); first > 0 {
			frames = append(frames, first)
			r.Receivers++
		}
		r.Packets += u.packets.Load()
		r.Bytes += u.bytes.Load()
		r.Reconnects += int(u.reconnects.Load())
		u.mu.Lock()
		r.Edges += len(u.streams)
		for _, s := range u.streams {
			if s.at.Load() > now-2500 {
				r.RecentEdges++
			}
		}
		u.mu.Unlock()
	}
	r.Rooms = make([]string, 0, len(seen))
	for id := range seen {
		r.Rooms = append(r.Rooms, id)
	}
	slices.Sort(r.Rooms)
	r.Joined = len(joins)
	r.P50 = percentile(joins, 50)
	r.P95 = percentile(joins, 95)
	r.FirstRTP = percentile(frames, 95)
}
