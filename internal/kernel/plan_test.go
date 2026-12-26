package kernel

import (
	"testing"

	"lk-network-lab/internal/scenario"
)

func TestCompile(t *testing.T) {
	presets := scenario.Presets()
	for _, i := range []int{0, 1, 2, 3, 4, 5, 6} {
		tree, err := Compile(Request{Scenario: presets[i], NAT: true, Approximate: true})
		if err != nil {
			t.Fatal(i, err)
		}
		if i == 5 && tree.Hops[tree.Index("branch")-1].Users != 2 {
			t.Fatal("shared branch not compiled")
		}
	}
	for _, q := range []Request{{Scenario: presets[0], NAT: true}, {Scenario: presets[6]}, {Scenario: presets[7], NAT: true}} {
		if _, err := Compile(q); err == nil {
			t.Error("unsupported combination accepted")
		}
	}
	p := presets[5]
	p.Peers[3].Path = []string{"wifi", "independent"}
	if _, err := Compile(Request{Scenario: p, NAT: true}); err == nil {
		t.Error("inconsistent topology")
	}
}
