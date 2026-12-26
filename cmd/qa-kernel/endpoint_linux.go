//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"

	"lk-network-lab/internal/kernel"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/traffic"
)

type clientConfig struct {
	Peer   scenario.Peer
	Target traffic.Target
	Probe  bool
	Index  byte
}

type meter struct {
	sync.Mutex
	value kernel.Endpoint
}

func (m *meter) media(tr *webrtc.TrackRemote) {
	for {
		pkt, _, err := tr.ReadRTP()
		if err != nil {
			return
		}
		m.Lock()
		v := &m.value
		now := time.Now().UnixMilli()
		if v.Last > 0 {
			v.Gap = max(v.Gap, now-v.Last)
		}
		v.Last = now
		v.Packets++
		v.Bytes += int64(len(pkt.Payload))
		m.Unlock()
	}
}

func endpoint() error {
	if os.Getuid() != 65534 {
		return errors.New("unprivileged endpoint required")
	}
	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	var cfg clientConfig
	if json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&cfg) != nil {
		return errors.New("bad endpoint configuration")
	}
	peer := cfg.Peer
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	m := &meter{value: kernel.Endpoint{ID: peer.ID}}
	cb := sdk.NewRoomCallback()
	cb.OnTrackSubscribed = func(tr *webrtc.TrackRemote, _ *sdk.RemoteTrackPublication, _ *sdk.RemoteParticipant) { go m.media(tr) }
	cb.OnReconnecting = func() { m.Lock(); m.value.Reconnects++; m.Unlock() }
	cb.OnReconnected = func() { m.Lock(); m.value.Recovered++; m.Unlock() }
	room, err := sdk.ConnectToRoom(cfg.Target.URL, sdk.ConnectInfo{APIKey: cfg.Target.Key, APISecret: cfg.Target.Secret, RoomName: "trial", ParticipantIdentity: peer.ID}, cb, sdk.WithAutoSubscribe(peer.Role != "publisher"), sdk.WithConnectTimeout(15*time.Second))
	if err != nil {
		return errors.New("endpoint connection failed")
	}
	defer room.Disconnect()
	if peer.Role != "subscriber" {
		p, err := traffic.Load(root + "/qa.ivf")
		if err != nil {
			return err
		}
		err = traffic.Publish(ctx, room, p, func() { m.Lock(); m.value.Published = true; m.Unlock() })
		if err != nil {
			return err
		}
	}
	if cfg.Probe && peer.Role != "publisher" {
		go m.probe(ctx, cfg.Index)
	}
	out := json.NewEncoder(os.Stdout)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		m.Lock()
		v := m.value
		m.Unlock()
		if v.Last > 0 {
			v.Gap = max(v.Gap, time.Now().UnixMilli()-v.Last)
		}
		v.State = string(room.ConnectionState())
		if err := out.Encode(v); err != nil {
			return err
		}
	}
	return nil
}
