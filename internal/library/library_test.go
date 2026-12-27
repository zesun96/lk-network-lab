package library

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lk-network-lab/internal/scenario"
)

func TestLifecycleAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := scenario.Presets()[0]
	p.Name = "  办公室 Wi-Fi  "
	one, err := s.Save("", "", p)
	if err != nil || one.Plan.Name != "办公室 Wi-Fi" {
		t.Fatal(one, err)
	}
	if _, err := s.Save("", "", p); !errors.Is(err, ErrDuplicate) {
		t.Fatal(err)
	}
	p.Name = "备份"
	copy, err := s.Save("", "", p)
	if err != nil || copy.ID == one.ID || copy.Plan.Fingerprint() != one.Plan.Fingerprint() {
		t.Fatal(copy, err)
	}
	p.Timeline[0].Down.Loss = 4.5
	fresh, err := s.Save(copy.ID, copy.Revision, p)
	if err != nil || fresh.Revision == copy.Revision || fresh.ID != copy.ID {
		t.Fatal(fresh, err)
	}
	if err := s.Delete(copy.ID, copy.Revision); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	if _, err := s.Save(copy.ID, copy.Revision, p); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	if _, err := s.Save(copy.ID, "", p); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}

	for _, name := range []string{"note.json", "0123456789abcdef.json", ".scenario-draft"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("unrelated or broken"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err = Open(dir)
	if err != nil || len(s.List()) != 2 {
		t.Fatal("restore", err)
	}
	original, err := s.Get(one.ID)
	if err != nil || original.Plan.Timeline[0].Down.Loss != 3 {
		t.Fatal("original changed", err)
	}
	restored, err := s.Get(fresh.ID)
	if err != nil || restored.Plan.Timeline[0].Down.Loss != 4.5 || restored.Revision != fresh.Revision {
		t.Fatal("copy changed", err)
	}
	if err := s.Delete(fresh.ID, fresh.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(fresh.ID); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.Save(fresh.ID, fresh.Revision, p); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if err := s.Delete("../note", one.Revision); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil || len(s.List()) != 1 || s.List()[0].ID != one.ID {
		t.Fatal("delete not durable", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "note.json")); err != nil || string(data) != "unrelated or broken" {
		t.Fatal(err)
	}
}

func TestConcurrentWritersAndValidation(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := scenario.Base("starter", 24000)
	p.Timeline = nil
	first, err := s.Save("", "", p)
	if err != nil || first.Plan.Timeline == nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for n := range cap(results) {
		wg.Go(func() {
			next := p
			next.Seed = int64(n + 10)
			_, err := s.Save(first.ID, first.Revision, next)
			results <- err
		})
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrChanged) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatal("expected one successful save", wins)
	}
	for _, name := range []string{"   ", "invalid\nname", strings.Repeat("汉", 54)} {
		p.Name = name
		if _, err := s.Save("", "", p); !errors.Is(err, ErrInvalid) {
			t.Fatal(name, err)
		}
	}
	if len(s.List()) != 1 {
		t.Fatal(s.List())
	}
}

func TestCapacityPreservesExistingFiles(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Save("", "", scenario.Base("starter", 10000))
	if err != nil {
		t.Fatal(err)
	}
	s.index["other"] = Summary{Name: "large", size: maxBytes}
	if _, err := s.Save(first.ID, first.Revision, scenario.Base("new", 30000)); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	got, err := s.Get(first.ID)
	if err != nil || got.Revision != first.Revision || got.Plan.Duration != 10000 {
		t.Fatal("existing data not preserved", err)
	}
}
