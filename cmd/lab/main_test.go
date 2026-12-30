package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lk-network-lab/internal/replay"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
)

func TestMeshTrace(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mesh-trace.json")
	run := func(flags ...string) error {
		return execute(t.Context(), append([]string{"mesh-trace", "-out", file}, flags...))
	}
	for _, args := range [][]string{{}, {"-primary", "wifi", "-backup", "wifi"}, {"-primary", "missing"}, {"-primary", "wifi", "trailing"}} {
		if run(args...) == nil {
			t.Fatal("invalid trace selection", args)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("invalid export created file: %v", err)
	}
	if err := run("-primary", "wifi", "-backup", "studio"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var trace scenario.InterconnectTrace
	if err := json.Unmarshal(data, &trace); err != nil || len(trace.Timeline) != 3 || trace.Timeline[0].Down.Loss != 3 {
		t.Fatal(trace, err)
	}
}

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

func TestDeriveAlignedGroup(t *testing.T) {
	dir := t.TempDir()
	capture, file := filepath.Join(dir, "group.json"), filepath.Join(dir, "plan.json")
	measurement := replay.Trace{Format: "lk-trace-v1", Duration: 6000, Rows: []replay.Point{{Row: result.Row{
		At: 2000, Origin: "client", Kind: "sample", Dir: "down", Duration: 1000, Packets: 90, Lost: 10,
	}}}}
	if err := save(capture, replay.Group{Format: "lk-traces-v1", Duration: measurement.Duration, Traces: []replay.Trace{measurement, measurement}}); err != nil {
		t.Fatal(err)
	}
	args := []string{"derive", "-in", capture, "-out", file, "-shared-kbps", "2500"}
	if err := execute(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	plan, err := load(file, 0)
	if err != nil || len(plan.Peers) != 2 || plan.Links[len(plan.Links)-1].Up.Rate != 2500 {
		t.Fatalf("plan: %+v, error: %v", plan, err)
	}
	for _, opt := range [][]string{{"-logs"}, {"-peer", "one"}, {"-shared-kbps", "60"}, {"-align-clocks"}} {
		if err = execute(t.Context(), append(args, opt...)); err == nil {
			t.Fatal(opt)
		}
	}
	for _, at := range []int64{1000, 5000} {
		p := replay.Point{Row: result.Row{At: at, Origin: "client", Kind: "clockSync"}}
		p.Detail.Clock, p.Detail.Uncertainty = 420, 6
		measurement.Rows = append(measurement.Rows, p)
	}
	if err = save(capture, replay.Group{Format: "lk-traces-v1", Duration: measurement.Duration, Traces: []replay.Trace{measurement, measurement}}); err != nil {
		t.Fatal(err)
	}
	if err = execute(t.Context(), append(args, "-align-clocks")); err != nil {
		t.Fatal(err)
	}
	plan, err = load(file, 0)
	if err != nil || len(plan.Reference.Alignment) != 2 || plan.Reference.Alignment[1].Shift != 420 {
		t.Fatal(err)
	}
}
