package scenario

import "errors"

// InterconnectTrace projects two selected media links onto the isolated
// cluster drill. The trace contains no host, interface, user or session names.
// Up travels west to east. Down travels east to west.
type InterconnectTrace struct {
	Version  int                 `json:"version"`
	Duration int                 `json:"durationMs"`
	Seed     int64               `json:"seed"`
	Paths    [2]InterconnectPath `json:"paths"`
	Timeline []InterconnectStep  `json:"timeline"`
}

type InterconnectPath struct {
	Up   Profile `json:"up"`
	Down Profile `json:"down"`
}

// A non-nil direction replaces the entire previous profile, including when
// it is empty. Missing directions stay unchanged.
type InterconnectStep struct {
	At   int      `json:"atMs"`
	Path int      `json:"path"`
	Up   *Profile `json:"up,omitempty"`
	Down *Profile `json:"down,omitempty"`
}

var (
	ErrMeshLinks         = errors.New("Choose one primary link and an optional different backup link.")
	ErrMeshOpportunities = errors.New("Packet delivery slots cannot be replayed on a cluster link.")
)

func (p Plan) Interconnect(primary, backup string) (InterconnectTrace, error) {
	if err := p.Validate(); err != nil {
		return InterconnectTrace{}, err
	}
	if primary == "" || primary == backup {
		return InterconnectTrace{}, ErrMeshLinks
	}
	out := InterconnectTrace{Version: 1, Duration: p.Duration, Seed: p.Seed, Timeline: []InterconnectStep{}}
	ids := map[string]int{primary: 1}
	if backup != "" {
		ids[backup] = 2
	}
	count := 0
	for _, l := range p.Links {
		if lane, ok := ids[l.ID]; ok {
			if l.Up.Opportunities != nil || l.Down.Opportunities != nil {
				return InterconnectTrace{}, ErrMeshOpportunities
			}
			out.Paths[lane-1] = InterconnectPath{Up: l.Up, Down: l.Down}
			count++
		}
	}
	if count != len(ids) {
		return InterconnectTrace{}, ErrMeshLinks
	}
	for _, e := range p.Timeline {
		lane, ok := ids[e.Link]
		if !ok || e.Up == nil && e.Down == nil {
			continue
		}
		if e.Up != nil && e.Up.Opportunities != nil || e.Down != nil && e.Down.Opportunities != nil {
			return InterconnectTrace{}, ErrMeshOpportunities
		}
		out.Timeline = append(out.Timeline, InterconnectStep{At: e.At, Path: lane, Up: e.Up, Down: e.Down})
	}
	return out, nil
}
