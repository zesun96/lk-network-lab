package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/pion/rtp/codecs"
)

var regions = []string{"syd", "usw", "fra"}

func identity(i int) string { return fmt.Sprintf("qa-%03d", i) }

// Resolve a physical publication to the original speaker and track. The SDK
// can see both a stale publisher and its replacement during lease handoff.
func resolve(who, name, sid string, dst, n, publishers int) (int, string, bool) {
	var p struct {
		Region string `json:"origin_region"`
		Peer   string `json:"participant_id"`
		SID    string `json:"source_track_sid"`
	}
	relayed := strings.HasPrefix(who, "fanout-pub:")
	if relayed {
		parts := strings.SplitN(who, ":", 4)
		suffix, ok := strings.CutPrefix(name, "relay:v1:")
		if !ok || len(name) > 512 || len(parts) != 4 || parts[2] == "" {
			return 0, "", false
		}
		raw, err := base64.RawURLEncoding.DecodeString(suffix)
		if err != nil || json.Unmarshal(raw, &p) != nil || parts[1] != p.Region || parts[3] != p.Peer {
			return 0, "", false
		}
		who, sid = p.Peer, p.SID
	} else if strings.HasPrefix(name, "relay:") {
		return 0, "", false
	}
	src, err := strconv.Atoi(strings.TrimPrefix(who, "qa-"))
	if err != nil || src < 0 || src >= publishers || identity(src) != who || sid == "" ||
		relayed != (src%n != dst) || (relayed && p.Region != regions[src%n]) {
		return 0, "", false
	}
	return src, sid, true
}

// The pinned SFU flushes downtracks with a fixed 31-byte VP8KeyFrame8x8
// (pkg/sfu/downtrack.go). Count it separately, including packets that arrive
// after replacement. A short payload or an arbitrary keyframe is insufficient.
func isFlush(payload []byte) bool {
	if len(payload) < 32 || len(payload) > 128 {
		return false
	}
	var vp8 codecs.VP8Packet
	body, err := vp8.Unmarshal(payload)
	if err != nil || len(body) < 31 || body[0] != 0x10 {
		return false
	}
	digest := sha256.Sum256(body[:31])
	return hex.EncodeToString(digest[:]) == "ef0161653d8b2b23aad46624b420af1d03ce48950e9fc85718028f91b50f9219"
}

type edge struct {
	mu                                 sync.Mutex
	route                              string
	source                             int
	last, bytes, packets, markers, gap int64
	origin, physical                   string
	changes, overlaps                  int
	// A -> B is replacement. A -> B -> A proves the RTP intervals overlapped.
	retired              map[string]bool
	flushes, lateFlushes int
}

func (e *edge) flush(physical string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flushes++
	if e.retired[physical] {
		e.lateFlushes++
	}
}

func (e *edge) packet(at int64, origin, physical string, size int, marker bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last != 0 {
		e.gap = max(e.gap, at-e.last)
		if physical != e.physical {
			if e.retired == nil {
				e.retired = map[string]bool{}
			}
			if e.retired[physical] {
				e.overlaps++
			}
			e.retired[e.physical] = true
			e.changes++
		}
	}
	e.last = max(at, e.last)
	e.physical, e.origin = physical, origin
	e.packets++
	e.bytes += int64(size)
	if marker {
		e.markers++
	}
}

// Age is the oldest last packet across the expected edges in this direction.
// Gap measures completed packet intervals, including an outage on recovery.
type route struct {
	Expected, Seen, Recent, Verified, OverlapEdges, ChangedEdges int
	Flushes, LateFlushes, LateFlushEdges                         int
	Bytes, Packets, Markers, Gap, Age                            int64
}

func (e *edge) add(r *route, now int64, expected string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r.Expected++
	r.Flushes += e.flushes
	r.LateFlushes += e.lateFlushes
	if e.lateFlushes > 0 {
		r.LateFlushEdges++
	}
	if e.last == 0 {
		return
	}
	r.Seen++
	if e.last > now-2500 {
		r.Recent++
	}
	if expected != "" && e.origin == expected {
		r.Verified++
	}
	if e.overlaps > 0 {
		r.OverlapEdges++
	}
	if e.changes > 0 {
		r.ChangedEdges++
	}
	r.Bytes += e.bytes
	r.Packets += e.packets
	r.Markers += e.markers
	r.Age = max(r.Age, now-e.last)
	r.Gap = max(r.Gap, e.gap)
	e.gap = 0
}
