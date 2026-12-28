package netem

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestLoss(t *testing.T) {
	for _, tc := range []struct {
		loss  float64
		burst int
		mean  float64
	}{{3, 2, 2}, {9, 4, 4}, {1.5, 4, 4}, {90, 2, 9}, {0.01, 200, 200}, {99.5, 200, 200}} {
		args := Loss(tc.loss, tc.burst)
		if len(args) != 6 || args[1] != "gemodel" || args[4] != "100%" || args[5] != "0%" {
			t.Fatal(args)
		}
		read := func(s string) float64 {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
			if err != nil || v <= 0 || v > 100 {
				t.Fatal(args)
			}
			return v / 100
		}
		p, r := read(args[2]), read(args[3])
		if math.Abs(100*p/(p+r)-tc.loss) > 0.00001 || math.Abs(1/r-tc.mean) > 0.00001 {
			t.Errorf("parameters %v missed target %+v", args, tc)
		}
	}
	for _, args := range [][]string{Loss(0, 3), Loss(100, 4), Loss(2, 0), Loss(6, 1)} {
		if len(args) != 4 || args[1] != "random" || args[3] != "0.00000000%" {
			t.Fatal(args)
		}
	}
}
