// Command lab-peer is a synthetic endpoint for one isolated PVE namespace.
// A room-bound grant is held in memory and is never written to logs or disk.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/gorilla/websocket"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"lk-network-lab/internal/physical"
	"lk-network-lab/internal/virtual"
)

func isolated(id string) bool {
	if runtime.GOOS != "linux" || (id != "a" && id != "b") {
		return false
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 2 {
		return false
	}
	phone, err := net.InterfaceByName("phone")
	if err != nil || phone.Flags&net.FlagUp == 0 {
		return false
	}
	ips, err := phone.Addrs()
	if err != nil {
		return false
	}
	want := map[string]string{"a": "10.61.10.20/24", "b": "10.61.20.20/24"}[id]
	for _, ip := range ips {
		if ip.String() == want {
			return true
		}
	}
	return false
}

func main() {
	addr := flag.String("controller", "", "Private address and port from enrollment")
	dir := flag.String("dir", "", "Directory for this peer certificate")
	id := flag.String("id", "", "Peer a or b")
	flag.Parse()
	if flag.NArg() != 0 || !isolated(*id) {
		log.Fatal("expected an isolated virtual phone network")
	}
	tlsConfig, err := physical.PeerIdentity(*dir, *addr, *id)
	if err != nil {
		log.Fatal("cannot load virtual phone identity")
	}
	// This standalone process has exactly one destination. Both SDK signal
	// paths must present the same peer certificate and ignore host proxies.
	websocket.DefaultDialer = &websocket.Dialer{TLSClientConfig: tlsConfig, HandshakeTimeout: 4 * time.Second}
	http.DefaultTransport = &http.Transport{TLSClientConfig: tlsConfig, IdleConnTimeout: 8 * time.Second}
	client := &http.Client{Transport: http.DefaultTransport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	http.DefaultClient = client
	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	ctx, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	run(ctx, client, *addr, *id)
}

type counters struct {
	mu   sync.Mutex
	data virtual.Heartbeat
	last time.Time
}

// A control timeout stops the media lease but does not erase evidence of
// the outage. Reuse counters only when the next grant names the same call.
func (c *counters) forCall(id string) *counters {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id != "" && c.data.Call == id {
		return c
	}
	return &counters{data: virtual.Heartbeat{Call: id}}
}

func (c *counters) failedPoll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.data.Call != "" {
		c.data.Missed++
	}
}

func (c *counters) pause() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data.Joined = false
	c.data.Reconnects++
}

func (c *counters) receive(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.last.IsZero() {
		c.data.Longest = max(c.data.Longest, now.Sub(c.last).Milliseconds())
	}
	c.data.Received++
	c.last = now
}

func (c *counters) snapshot(now time.Time) virtual.Heartbeat {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.data
	if !c.last.IsZero() {
		h.Gap = max(int64(0), now.Sub(c.last).Milliseconds())
		h.Longest = max(h.Longest, h.Gap)
	}
	return h
}

func poll(ctx context.Context, c *http.Client, addr string, h virtual.Heartbeat) (virtual.Grant, bool) {
	var g virtual.Grant
	b, _ := json.Marshal(h)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+addr+"/v1/peer", bytes.NewReader(b))
	if err != nil {
		return g, false
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return g, false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&g) != nil {
		return g, false
	}
	return g, (g.Call == "" && g.Token == "") || (len(g.Call) == 24 && g.Token != "")
}

func run(ctx context.Context, client *http.Client, addr, id string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lease time.Time
	var active string
	var release func()
	metrics := new(counters)
	stop := func() {
		if release != nil {
			release()
			release = nil
		}
		active = ""
	}
	defer stop()
	expire := func() {
		stop()
		metrics.pause()
		log.Print("media lease expired; retaining the call counters")
	}
	offline := false
	for ctx.Err() == nil {
		sample := metrics.snapshot(time.Now())
		// Never let a pending control request extend an active media lease.
		var g virtual.Grant
		var ok bool
		if active != "" {
			request, cancel := context.WithDeadline(ctx, lease)
			g, ok = poll(request, client, addr, sample)
			cancel()
			if !time.Now().Before(lease) {
				expire()
			}
		} else {
			g, ok = poll(ctx, client, addr, sample)
		}
		if !ok {
			metrics.failedPoll()
			if !offline && ctx.Err() == nil {
				log.Print("controller unavailable")
			}
			offline = true
		} else {
			if offline {
				log.Print("controller online")
				offline = false
			}
			lease = time.Now().Add(virtual.Lease)
			if g.Call != active || (g.Call == "" && sample.Call != "") {
				stop()
				metrics = metrics.forCall(g.Call)
				if g.Call != "" && ctx.Err() == nil {
					active = g.Call
					release = join(ctx, metrics, "wss://"+addr, id, g.Token)
				}
			}
		}
		var deadline <-chan time.Time
		if active != "" && time.Until(lease) <= time.Second {
			deadline = time.After(time.Until(lease))
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline:
			expire()
		case <-ticker.C:
		}
	}
}

// The returned function always waits for the previous room to close before
// another grant can reuse this device identity.
func join(parent context.Context, m *counters, addr, id, token string) func() {
	ctx, cancel := context.WithTimeout(parent, virtual.Duration)
	done := make(chan struct{})
	go maintain(ctx, done, m, addr, id, token)
	return func() { cancel(); <-done }
}

func maintain(ctx context.Context, done chan struct{}, m *counters, addr, id, token string) {
	defer close(done)
	for ctx.Err() == nil {
		call(ctx, m, addr, id, token)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		m.data.Joined = false
		m.data.Reconnects++
		count := m.data.Reconnects
		m.mu.Unlock()
		if count == 1 {
			log.Print("virtual call interrupted; retrying")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func call(ctx context.Context, m *counters, addr, id, token string) {
	silence := []byte{0xf8, 0xff, 0xfe}
	disconnected := make(chan struct{}, 1)
	cb := sdk.NewRoomCallback()
	cb.OnDisconnected = func() {
		select {
		case disconnected <- struct{}{}:
		default:
		}
	}
	cb.OnReconnecting = func() { m.mu.Lock(); m.data.Joined = false; m.data.Reconnects++; m.mu.Unlock() }
	cb.OnReconnected = func() { m.mu.Lock(); m.data.Joined = true; m.mu.Unlock() }
	other := map[string]string{"a": "virtual-b", "b": "virtual-a"}[id]
	cb.OnTrackSubscribed = func(tr *webrtc.TrackRemote, _ *sdk.RemoteTrackPublication, p *sdk.RemoteParticipant) {
		if tr.Kind() != webrtc.RTPCodecTypeAudio || p.Identity() != other {
			return
		}
		go func() {
			for ctx.Err() == nil {
				pkt, _, err := tr.ReadRTP()
				if err != nil {
					return
				}
				if bytes.Equal(pkt.Payload, silence) {
					m.receive(time.Now())
				}
			}
		}()
	}
	room, err := sdk.ConnectToRoomWithToken(addr, token, cb, sdk.WithAutoSubscribe(true), sdk.WithConnectTimeout(5*time.Second))
	if err != nil {
		return
	}
	defer room.Disconnect()
	track, err := sdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2})
	if err != nil {
		return
	}
	if _, err = room.LocalParticipant.PublishTrack(track, &sdk.TrackPublicationOptions{Name: "virtual-opus", DisableDTX: true}); err != nil {
		return
	}
	m.mu.Lock()
	m.data.Joined = true
	m.data.SID = room.LocalParticipant.SID()
	m.mu.Unlock()
	const frame = 20 * time.Millisecond
	tick := time.NewTicker(frame)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-disconnected:
			return
		case <-tick.C:
			if track.WriteSample(media.Sample{Data: silence, Duration: frame}, nil) != nil {
				return
			}
			m.mu.Lock()
			m.data.Sent++
			m.mu.Unlock()
		}
	}
}
