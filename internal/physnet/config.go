// Package physnet applies bounded network profiles to the QA media path on
// dedicated, locally configured Linux gateway interfaces.
package physnet

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"strings"

	"lk-network-lab/internal/scenario"
)

// Port identifies a dedicated, tester-facing L3 interface.
type Port struct {
	ID        string `json:"id"`
	Interface string `json:"interface"`
	Subnet    string `json:"subnet"`
}

type Config struct {
	Bridge   *LinuxBridge `json:"bridge,omitempty"`
	Ports    []Port       `json:"ports"`
	Server   string       `json:"server"`
	UDP      int          `json:"udp"`
	TCP      int          `json:"tcp"`
	StateDir string       `json:"-"`
}

// Target cannot supply interface names or upstream destinations.
type Target struct{ Port, Client string }

// Counters describe the netem queue. Backlog and Bytes use bytes. Drops
// includes both programmed loss and overflow. Bytes and Packets are dequeued.
type Counters struct {
	Bytes   uint64 `json:"bytes"`
	Packets uint64 `json:"packets"`
	Drops   uint64 `json:"drops"`
	Backlog uint64 `json:"backlog"`
}

var interfaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$`)

func validInterface(s string) bool {
	return interfaceName.MatchString(s) && s != "lo" && !strings.HasPrefix(s, "ifb") && !strings.HasPrefix(s, "lkifb")
}

// New validates the local configuration without reading or changing the host.
func New(cfg Config) (*Engine, error) {
	server, err := netip.ParseAddr(cfg.Server)
	if err != nil || !server.Is4() || !server.IsPrivate() {
		return nil, errors.New("the QA server must be a private IPv4 address")
	}
	for _, p := range []int{cfg.UDP, cfg.TCP} {
		if p < 1024 || p > 65535 || p == 9443 || p == 8790 || p == 9543 {
			return nil, errors.New("a dedicated QA media port is required")
		}
	}
	if len(cfg.Ports) < 1 || len(cfg.Ports) > 64 {
		return nil, errors.New("configure 1..64 test ports")
	}
	ports := map[string]Port{}
	for _, p := range cfg.Ports {
		subnet, err := netip.ParsePrefix(p.Subnet)
		if err != nil || !subnet.Addr().Is4() || !subnet.Addr().IsPrivate() || subnet.Masked() != subnet || subnet.Bits() < 16 || subnet.Bits() > 30 || subnet.Contains(server) {
			return nil, fmt.Errorf("test subnet for %q must be a separate private IPv4 /16../30 network", p.ID)
		}
		if !scenario.ValidID(p.ID) || !validInterface(p.Interface) {
			return nil, errors.New("invalid test port ID or interface name")
		}
		for _, old := range ports {
			if old.ID == p.ID || old.Interface == p.Interface || netip.MustParsePrefix(old.Subnet).Overlaps(subnet) {
				return nil, errors.New("duplicate test port or overlapping subnets")
			}
		}
		ports[p.ID] = p
	}
	if cfg.StateDir == "" {
		cfg.StateDir = "/run/lk-network-lab/physnet"
	}
	dir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	if cfg.Bridge != nil {
		if err := cfg.Bridge.validate(ports); err != nil {
			return nil, err
		}
	}
	return &Engine{bridge: cfg.Bridge, ports: ports, server: cfg.Server, udp: cfg.UDP, tcp: cfg.TCP, dir: dir, run: command}, nil
}

func (e *Engine) target(t Target) (Port, error) {
	p, ok := e.ports[t.Port]
	if !ok {
		return Port{}, errors.New("unknown test port")
	}
	if t.Client != "" {
		prefix := netip.MustParsePrefix(p.Subnet)
		client, err := netip.ParseAddr(t.Client)
		if err != nil || !prefix.Contains(client) || prefix.Addr() == client || !prefix.Contains(client.Next()) {
			return Port{}, errors.New("client address is outside the selected test port's usable host range")
		}
	}
	return p, nil
}

func Validate(up, down scenario.Profile) error {
	for _, p := range []scenario.Profile{up, down} {
		if !p.Valid() || p.Opportunities != nil {
			return errors.New("invalid physical network profile or unsupported delivery slots")
		}
		if p.Queue > 0 && p.Rate == 0 {
			return errors.New("a queue duration needs a rate limit")
		}
		if p.Burst > 1 && p.Loss == 0 {
			return errors.New("burst loss needs a nonzero loss rate")
		}
	}
	return nil
}

func (e *Engine) Validate(up, down scenario.Profile) error { return Validate(up, down) }
