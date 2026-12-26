package scenario

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const MaxOpportunities = 240000
const OpportunityBytes = 1500

// Opportunities represents a Mahimahi-style byte service clock. Simultaneous
// timestamps are allowed. Period zero means play once, including the last slot.
type Opportunities struct {
	Times  []int `json:"timesMs"`
	Period int   `json:"periodMs,omitempty"`
}

func (o *Opportunities) Validate() error {
	if o == nil {
		return nil
	}
	if len(o.Times) == 0 || len(o.Times) > MaxOpportunities {
		return errors.New("provide 1..240000 delivery timestamps")
	}
	last := 0
	for i, t := range o.Times {
		if t < last || t > MaxDuration {
			return fmt.Errorf("invalid or decreasing delivery time at line %d", i+1)
		}
		last = t
	}
	if o.Period < 0 || o.Period > MaxDuration || o.Period > 0 && o.Period < last {
		return errors.New("period must be zero or at least the last timestamp and at most 300000 ms")
	}
	return nil
}
func ReadOpportunities(r io.Reader, period int) (*Opportunities, error) {
	o := &Opportunities{Period: period}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		t, err := strconv.ParseUint(line, 10, 32)
		if err != nil || len(o.Times) >= MaxOpportunities {
			return nil, errors.New("expected up to 240000 integer timestamps, one per line")
		}
		o.Times = append(o.Times, int(t))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return o, o.Validate()
}
func (p Plan) opportunityCount() int {
	total := 0
	count := func(profile *Profile) {
		if profile != nil && profile.Opportunities != nil {
			total += len(profile.Opportunities.Times)
		}
	}
	for _, l := range p.Links {
		count(&l.Up)
		count(&l.Down)
	}
	for _, e := range p.Timeline {
		count(e.Up)
		count(e.Down)
	}
	return total
}
