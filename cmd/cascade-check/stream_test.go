package main

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"testing"

	"lk-network-lab/internal/traffic"
)

func TestAttribution(t *testing.T) {
	payload := `{"origin_region":"syd","participant_id":"qa-003","source_track_sid":"TR_origin"}`
	label := "relay:v1:" + base64.RawURLEncoding.EncodeToString([]byte(payload))
	owner := "fanout-pub:syd:relay-0:qa-003"
	for _, tt := range []struct {
		who, label string
		dst        int
		want       string
	}{
		{"qa-003", "camera", 0, "TR_local"},
		{owner, label, 1, "TR_origin"},
		{strings.Replace(owner, "relay-0", "relay-1", 1), label, 2, "TR_origin"},
		{owner, label, 0, ""},
		{"qa-003", label, 1, ""},
		{"qa-003", label, 0, ""},
		{"qa-003", "camera", 1, ""},
		{"qa-300", "camera", 0, ""},
		{"qa-3", "camera", 0, ""},
		{owner, "relay:v1:!", 2, ""},
		{owner, "relay:v1:" + strings.Repeat("a", 513), 2, ""},
		{"fanout-pub:fra:relay-0:qa-003", label, 1, ""},
		{"fanout-pub:syd:relay-0:qa-004", label, 1, ""},
		{"fanout-pub:syd::qa-003", label, 1, ""},
	} {
		src, sid, ok := resolve(tt.who, tt.label, "TR_local", tt.dst, 3, 6)
		if ok != (tt.want != "") || sid != tt.want || (ok && src != 3) {
			t.Fatalf("unexpected attribution of %q on %d: %d %q %v", tt.who, tt.dst, src, sid, ok)
		}
	}
}

func TestLogicalGrid(t *testing.T) {
	for n := 1; n <= 3; n++ {
		e := experiment{plan: traffic.Plan{Peers: 300, Publishers: 17, Subscriptions: 16}, targets: make([]traffic.Target, n)}
		e.prepare()
		for i, m := range e.links {
			if len(m) != 16 || m[i] != nil {
				t.Fatalf("invalid subscriptions for %d", i)
			}
		}
		sample := e.sample()
		var count int
		for _, r := range sample.Routes {
			count += r.Expected
		}
		if count != 4800 || len(sample.Routes) != n*n {
			t.Fatalf("bad grid for %d regions: %d", n, count)
		}
	}
}

func TestRTPHandoff(t *testing.T) {
	var e edge
	e.packet(1000, "original", "first", 100, true)
	e.packet(1100, "original", "first", 90, false)
	var old route
	e.add(&old, 3600, "wrong")
	if old.Seen != 1 || old.Verified != 0 || old.Recent != 0 || old.Gap != 100 || old.Bytes != 190 || old.Markers != 1 {
		t.Fatalf("incorrect stale or mismatched edge: %+v", old)
	}
	e.packet(10100, "original", "new", 80, true)
	var current route
	e.add(&current, 10110, "original")
	if current.Verified != 1 || current.Recent != 1 || current.ChangedEdges != 1 || current.OverlapEdges != 0 || current.Gap != 9000 || current.Age != 10 {
		t.Fatalf("handoff not attributed: %+v", current)
	}
	e.packet(10120, "original", "first", 60, true)
	var duplicate route
	e.add(&duplicate, 10140, "original")
	if duplicate.Expected != 1 || duplicate.Recent != 1 || duplicate.OverlapEdges != 1 || duplicate.Gap != 20 {
		t.Fatalf("overlap inflated receivers or missed: %+v", duplicate)
	}
}

func TestLateDowntrackFlush(t *testing.T) {
	// VP8 RTP descriptor followed by LiveKit's fixed 8x8 decoder flush frame.
	buf, err := hex.DecodeString("101002009d012a080008000047088585888584880202000c0d6000feffab5080")
	if err != nil || !isFlush(buf) || isFlush(buf[:len(buf)-1]) {
		t.Fatal("flush frame not recognized")
	}
	buf[15] ^= 1
	if isFlush(buf) {
		t.Fatal("different payload matched flush fingerprint")
	}
	var e edge
	e.packet(10, "origin", "old", 80, true)
	e.packet(20, "origin", "new", 80, true)
	e.flush("old")
	var s route
	e.add(&s, 3100, "origin")
	if s.Flushes != 1 || s.LateFlushEdges != 1 || s.LateFlushes != 1 || s.Recent != 0 || s.OverlapEdges != 0 || s.Packets != 2 {
		t.Fatalf("decoder flush counted as media: %+v", s)
	}
}

func TestConcurrentSample(t *testing.T) {
	var e edge
	var wg sync.WaitGroup
	for _, id := range []string{"x", "y"} {
		wg.Go(func() {
			for i := int64(1); i <= 500; i++ {
				e.packet(i, "a", id, 2, true)
			}
		})
	}
	for i := int64(1); i <= 500; i++ {
		e.add(&route{}, i, "a")
	}
	wg.Wait()
	var result route
	e.add(&result, 500, "a")
	if result.Packets != 1000 || result.Expected != 1 || result.Recent != 1 {
		t.Fatalf("bad totals: %+v", result)
	}
}
