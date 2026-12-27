// Command physical-peer is a synthetic Opus endpoint for physical_linux.py.
// It reads a disposable credential from stdin and emits only RTP arrival times.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/go-logr/logr"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func main() {
	if !run() {
		fmt.Fprintln(os.Stderr, "isolated LiveKit endpoint failed")
		os.Exit(1)
	}
}

func run() bool {
	ns, err := os.Readlink("/proc/self/ns/net")
	initNS, e := os.Readlink("/proc/1/ns/net")
	if os.Getenv("LK_PHYSNET_TEST") != "1" || err != nil || e != nil || ns == initNS {
		return false
	}
	var cfg struct{ Key, Secret, ID string }
	if json.NewDecoder(io.LimitReader(os.Stdin, 1024)).Decode(&cfg) != nil || len(cfg.Secret) < 32 || cfg.ID != "a" && cfg.ID != "b" {
		return false
	}
	phone, err := net.InterfaceByName("phone")
	if err != nil {
		return false
	}
	ips, err := phone.Addrs()
	if err != nil {
		return false
	}
	want := map[string]string{"a": "10.61.10.20/24", "b": "10.61.20.20/24"}[cfg.ID]
	found := false
	for _, ip := range ips {
		found = found || ip.String() == want
	}
	if !found {
		return false
	}

	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	silence := []byte{0xf8, 0xff, 0xfe}
	cb := sdk.NewRoomCallback()
	cb.OnTrackSubscribed = func(tr *webrtc.TrackRemote, _ *sdk.RemoteTrackPublication, peer *sdk.RemoteParticipant) {
		if tr.Kind() != webrtc.RTPCodecTypeAudio || peer.Identity() == cfg.ID {
			return
		}
		go func() {
			for {
				pkt, _, err := tr.ReadRTP()
				if err != nil {
					return
				}
				if bytes.Equal(pkt.Payload, silence) {
					fmt.Println(time.Now().UnixMilli())
				}
			}
		}()
	}
	room, err := sdk.ConnectToRoom("ws://192.168.3.147:9443", sdk.ConnectInfo{APIKey: cfg.Key, APISecret: cfg.Secret, RoomName: "private-vlan-test", ParticipantIdentity: cfg.ID}, cb, sdk.WithAutoSubscribe(true), sdk.WithConnectTimeout(12*time.Second))
	if err != nil {
		return false
	}
	defer room.Disconnect()
	track, err := sdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2})
	if err != nil {
		return false
	}
	if _, err = room.LocalParticipant.PublishTrack(track, &sdk.TrackPublicationOptions{Name: "fixture", DisableDTX: true}); err != nil {
		return false
	}
	const frame = 20 * time.Millisecond
	tick := time.NewTicker(frame)
	defer tick.Stop()
	until := time.Now().Add(45 * time.Second)
	for now := range tick.C {
		if now.After(until) {
			break
		}
		if err := track.WriteSample(media.Sample{Data: silence, Duration: frame}, nil); err != nil {
			return false
		}
	}
	return true
}
