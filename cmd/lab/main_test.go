package main

import (
	"os"
	"path/filepath"
	"testing"

	"lk-network-lab/internal/scenario"
)

func TestOfflineWorkflow(t *testing.T) {
	f := filepath.Join(t.TempDir(), "plan.json")
	for _, cmd := range [][]string{{"presets", "-preset", "0", "-out", f}, {"validate", "-plan", f}} {
		if err := execute(t.Context(), cmd); err != nil {
			t.Fatal(err)
		}
	}
	p, err := load(f, 0)
	if err != nil || p.Fingerprint() != scenario.Presets()[0].Fingerprint() {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{{"presets", "-preset", "100"}, {"serve", "-addr", "0.0.0.0:80"}, {"compare"}, {"derive", "-logs"}} {
		if err := execute(t.Context(), cmd); err == nil {
			t.Fatal(cmd)
		}
	}
	raw := filepath.Join(t.TempDir(), "observer.jsonl")
	os.WriteFile(raw, []byte("{\"room\":\"R\",\"peer\":\"P\",\"origin\":\"client\",\"kind\":\"sample\",\"at\":5000,\"dir\":\"down\",\"duration\":1000,\"packets\":90,\"lost\":10}\n"), 0600)
	if err = execute(t.Context(), []string{"derive", "-logs", "-room", "R", "-peer", "P", "-from", "1000", "-to", "10000", "-out", f, raw}); err != nil {
		t.Fatal(err)
	}
	p, err = load(f, 0)
	if err != nil || p.Reference.PeakLoss != 10 {
		t.Fatal(err)
	}
}
