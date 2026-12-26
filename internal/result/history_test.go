package result

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"lk-network-lab/internal/scenario"
)

func fixture(i int) *Run {
	p := scenario.Base("baseline", 5000)
	return &Run{ID: fmt.Sprintf("%016x", i), Build: "a", Plan: p, Fingerprint: p.Fingerprint(), Start: int64(i), End: int64(i) + 5000, Quality: map[string]*Quality{"viewer": {Frames: 40, Flowing: true, MaxFrameGap: int64(i)}, "sender": {Samples: 4}}}
}
func TestRetentionAndReload(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "other.json")
	os.WriteFile(file, []byte("keep"), 0600)
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= MaxHistory+1; i++ {
		if err = h.Save(fixture(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err = h.Save(fixture(20)); err == nil {
		t.Fatal("overwrote report")
	}
	if _, err = h.Read(fixture(1).ID); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err = h.Read("../other"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	h, err = Open(dir)
	if err != nil || len(h.List()) != MaxHistory || h.List()[0].ID != fixture(MaxHistory+1).ID {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal(err)
	}
}
func TestCompare(t *testing.T) {
	var s []Summary
	for i := 1; i <= 20; i++ {
		r := fixture(i)
		if i == 2 {
			q := r.Quality["viewer"]
			q.Reconnects = 1
			q.Recovered = 1
			q.RecoveryMs = 3200
		}
		s = append(s, r.Summary())
	}
	next := fixture(21)
	next.Revision = "next"
	s = append(s, next.Summary())
	groups, err := Compare(s)
	if err != nil || len(groups) != 4 {
		t.Fatal(err)
	}
	v := groups[2]
	if v.Peer != "viewer" || v.Runs != 20 || v.GapP50 != 10 || v.GapP95 != 19 || v.RecoveryP95 != 3200 {
		t.Fatal(v)
	}
	if _, err = Compare(append(s, s[0])); err == nil {
		t.Fatal("duplicate run")
	}
	s[0].Fingerprint = "other"
	if _, err = Compare(s); err == nil {
		t.Fatal("mixed scenarios")
	}
}
