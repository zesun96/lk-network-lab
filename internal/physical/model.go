// Package physical maps a single scenario link to an enrolled, dedicated test port.
package physical

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
	"lk-network-lab/internal/result"
	"lk-network-lab/internal/scenario"
	"lk-network-lab/internal/virtual"
)

const (
	Heartbeat    = time.Second
	Lease        = 6 * time.Second
	MaxSteps     = 301
	HistoryLimit = 50
)

var (
	portID = regexp.MustCompile("^[a-z][a-z0-9-]{0,19}$")
	joinID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
)

type Link struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	SSID string `json:"ssid"`
	Port string `json:"port"`
	VLAN int    `json:"vlan"`
}
type Topology struct {
	Revision uint64   `json:"revision"`
	Mode     string   `json:"mode"`
	Gateway  string   `json:"gateway"`
	Switch   string   `json:"switch"`
	Links    []Link   `json:"links"`
	Network  *Network `json:"network,omitempty"`
}

func DefaultTopology() Topology {
	return Topology{Revision: 1, Mode: "vlan", Gateway: "QA gateway", Switch: "Lab switch", Links: []Link{
		{"a", "AP A", "QA-A", "P1", 110}, {"b", "AP B", "QA-B", "P2", 120},
	}}
}
func label(v string, required bool) bool {
	return (!required || strings.TrimSpace(v) != "") && utf8.RuneCountInString(v) <= 64 && strings.IndexFunc(v, unicode.IsControl) < 0
}
func validMode(mode string) bool {
	return mode == "vlan" || mode == "direct" || mode == "routers" || mode == "roam"
}

func (t Topology) Validate() error {
	if t.Network != nil {
		l, err := Analyze(DesignFrom(t))
		if err != nil {
			return err
		}
		if t.Gateway != l.Topology.Gateway || t.Switch != l.Topology.Switch || !slices.Equal(t.Links, l.Topology.Links) {
			return errors.New("topology labels do not match the device network")
		}
		return nil
	}
	if !validMode(t.Mode) {
		return errors.New("unknown wiring mode")
	}
	if !label(t.Gateway, true) || !label(t.Switch, false) || len(t.Links) < 1 || len(t.Links) > 8 {
		return errors.New("provide a gateway and 1 to 8 links")
	}
	seen := map[string]bool{}
	for _, l := range t.Links {
		if seen[l.ID] || !portID.MatchString(l.ID) || !label(l.Name, true) || !label(l.SSID, false) || !label(l.Port, false) || l.VLAN < 0 || l.VLAN > 4094 {
			return errors.New("invalid link label, VLAN or duplicate port ID")
		}
		seen[l.ID] = true
	}
	return nil
}

type Mapping struct {
	Target    string `json:"target"`
	Client    string `json:"client"`
	Direction string `json:"direction"`
	Link      string `json:"link"`
	Revision  uint64 `json:"revision"`
}
type Request struct {
	Mapping
	ExpectedSubnet string        `json:"expectedSubnet,omitempty"`
	Plan           scenario.Plan `json:"plan"`
	Live           bool          `json:"live"`
	Fingerprint    string        `json:"fingerprint"`
	JoinID         string        `json:"joinId,omitempty"`
}
type Step struct {
	At   int              `json:"atMs"`
	Up   scenario.Profile `json:"up"`
	Down scenario.Profile `json:"down"`
}
type Preview struct {
	Duration    int      `json:"durationMs"`
	Fingerprint string   `json:"fingerprint"`
	Warnings    []string `json:"warnings"`
	Steps       []Step   `json:"steps"`
}
type Port struct {
	VLAN   int    `json:"vlan,omitempty"`
	ID     string `json:"id"`
	Subnet string `json:"subnet"`
	Up     bool   `json:"up"`
	Rx     uint64 `json:"rxBytes"`
	Tx     uint64 `json:"txBytes"`
	RxBps  uint64 `json:"rxBps"`
	TxBps  uint64 `json:"txBps"`
}

// ControlTiming describes the preceding gateway HTTP request, outside
// the media filters. A failed request has a duration but no valid RTT.
type ControlTiming struct {
	Elapsed  uint32 `json:"elapsedMs"`
	Failures uint32 `json:"failures"`
}

type Agent struct {
	BurstModel string                `json:"burstModel,omitempty"`
	Control    *ControlTiming        `json:"control,omitempty"`
	Configured bool                  `json:"configured"`
	Enabled    bool                  `json:"enabled"`
	Online     bool                  `json:"online"`
	LastSeen   int64                 `json:"lastSeen"`
	Ports      []Port                `json:"ports"`
	Readings   []physmetrics.Reading `json:"readings"`
}
type Counters struct {
	Bytes   uint64 `json:"bytes"`
	Packets uint64 `json:"packets"`
	Drops   uint64 `json:"drops"`
	Backlog uint64 `json:"backlog"`
}

func counts(c physnet.Counters) Counters { return Counters{c.Bytes, c.Packets, c.Drops, c.Backlog} }

type Progress struct {
	State   string   `json:"state"`
	Error   string   `json:"error,omitempty"`
	Applied int      `json:"applied"`
	Up      Counters `json:"up"`
	Down    Counters `json:"down"`
	Elapsed int      `json:"elapsedMs"`
}
type Run struct {
	Move *physnet.Move `json:"move,omitempty"`
	Mapping
	Policy string `json:"policy,omitempty"`
	Subnet string `json:"subnet,omitempty"`
	Progress
	ID          string `json:"id"`
	Live        bool   `json:"live"`
	JoinID      string `json:"joinId,omitempty"`
	Name        string `json:"name"`
	Duration    int    `json:"durationMs"`
	Fingerprint string `json:"fingerprint"`
	Started     int64  `json:"started"`
	Finished    int64  `json:"finished,omitempty"`
}
type Sample struct {
	Control *ControlTiming  `json:"control,omitempty"`
	Virtual *virtual.Status `json:"virtual,omitempty"`
	At      int64           `json:"at"`
	Progress
	Port     *Port                 `json:"port,omitempty"`
	Readings []physmetrics.Reading `json:"readings,omitempty"`
}
type Report struct {
	Run
	BurstModel   string          `json:"burstModel,omitempty"`
	ControlStart *ControlTiming  `json:"controlStart,omitempty"`
	Recovery     *MediaRecovery  `json:"recovery,omitempty"`
	VirtualStart *virtual.Status `json:"virtualStart,omitempty"`
	SFURows      []result.Row    `json:"sfuRows,omitempty"`
	Topology     Topology        `json:"topology"`
	Plan         scenario.Plan   `json:"plan"`
	Steps        []Step          `json:"steps"`
	Warnings     []string        `json:"warnings"`
	Confirmed    []int           `json:"confirmedMs"`
	Samples      []Sample        `json:"samples"`
}

func validClient(client string) bool {
	if client == "" {
		return true
	}
	ip, err := netip.ParseAddr(client)
	return err == nil && ip.Is4() && ip.IsPrivate()
}
func Compile(t Topology, q Request) (Preview, error) {
	p := Preview{Duration: q.Plan.Duration, Warnings: []string{"Only direct QA media is affected"}}
	if err := q.Plan.Validate(); err != nil {
		return p, err
	}
	if q.Revision != t.Revision {
		return p, errors.New("topology changed, refresh and preview again")
	}
	if q.JoinID != "" && !joinID.MatchString(q.JoinID) {
		return p, errors.New("invalid join ID")
	}
	var found bool
	for _, l := range t.Links {
		if l.ID == q.Target {
			found = true
		}
	}
	if !found || !validClient(q.Client) {
		return p, errors.New("select an existing port and a private IPv4 client or leave the client empty")
	}
	switch q.Direction {
	case "both":
	case "up", "down":
		p.Warnings = append(p.Warnings, "The other direction stays unshaped")
	default:
		return p, errors.New("invalid direction")
	}
	if len(q.Plan.Links) > 1 {
		p.Warnings = append(p.Warnings, "Only the selected link is mapped")
	}
	var current Step
	var ignored, burst bool
	found = false
	for _, l := range q.Plan.Links {
		if l.ID == q.Link {
			current = Step{0, l.Up, l.Down}
			ignored = l.Signal
			found = true
		}
	}
	if !found {
		return p, errors.New("unknown scenario link")
	}
	add := func(s Step) {
		if q.Direction == "up" {
			s.Down = scenario.Profile{}
		}
		if q.Direction == "down" {
			s.Up = scenario.Profile{}
		}
		n := len(p.Steps)
		if n > 0 && p.Steps[n-1].At == s.At {
			p.Steps = p.Steps[:n-1]
			n--
		}
		if n > 0 && p.Steps[n-1].Up == s.Up && p.Steps[n-1].Down == s.Down {
			return
		}
		p.Steps = append(p.Steps, s)
	}
	add(current)
	for _, change := range q.Plan.Timeline {
		if change.Peer != "" || change.Signal != nil {
			ignored = true
		}
		if change.Link != q.Link {
			continue
		}
		current.At = change.At
		if change.Up != nil {
			current.Up = *change.Up
		}
		if change.Down != nil {
			current.Down = *change.Down
		}
		add(current)
	}
	if ignored {
		p.Warnings = append(p.Warnings, "Signaling, route changes and SDK actions are excluded")
	}
	if err := validateSteps(p.Steps, p.Duration); err != nil {
		return p, err
	}
	for _, s := range p.Steps {
		if s.Up.Burst > 1 || s.Down.Burst > 1 {
			burst = true
		}
	}
	if burst {
		p.Warnings = append(p.Warnings, "Burst loss is approximated by the kernel")
	}
	data, _ := json.Marshal([]any{t, q.Mapping, q.Plan})
	digest := sha256.Sum256(data)
	p.Fingerprint = hex.EncodeToString(digest[:16])
	return p, nil
}

func validateSteps(steps []Step, duration int) error {
	if duration < 3000 || duration > scenario.MaxDuration || len(steps) == 0 || len(steps) > MaxSteps || steps[0].At != 0 {
		return errors.New("invalid run duration or too many physical changes")
	}
	for i, s := range steps {
		if s.At >= duration || i > 0 && s.At-steps[i-1].At < 100 {
			return errors.New("physical changes must be at least 100 ms apart")
		}
		if !s.Up.Valid() || !s.Down.Valid() {
			return errors.New("invalid shaping profile")
		}
		if err := physnet.Validate(s.Up, s.Down); err != nil {
			return err
		}
	}
	return nil
}
