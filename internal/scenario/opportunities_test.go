package scenario

import (
	"strings"
	"testing"
)

func TestTraceValidation(t *testing.T) {
	o, err := ReadOpportunities(strings.NewReader("0\r\n10\n10\n20\n"), 20)
	if err != nil || len(o.Times) != 4 {
		t.Fatal(err)
	}
	p := Base("scheduled", 8000)
	fp := p.Fingerprint()
	p.Links[1].Down.Opportunities = o
	if err := p.Validate(); err != nil || p.Fingerprint() == fp {
		t.Fatal(err)
	}
	p.Links[1].Down.Rate = 1
	if p.Validate() == nil {
		t.Fatal("ambiguous rate and delivery clock")
	}
	for _, s := range []string{"", "1\n0", "-5", "2.5", "200\n", "x"} {
		if _, err := ReadOpportunities(strings.NewReader(s), 120); err == nil {
			t.Error("invalid", s)
		}
	}
}
