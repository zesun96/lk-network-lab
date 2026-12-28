package physical

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"

	"lk-network-lab/internal/physnet"
)

// The policy contains capabilities of the QA shaper. It cannot change
// management addresses, media destinations, credentials or interface names.
type Rule struct {
	Switch     string   `json:"switch,omitempty"`
	Socket     string   `json:"socket,omitempty"`
	Port       string   `json:"port"`
	Subnet     string   `json:"subnet"`
	VLAN       int      `json:"vlan"`
	Scope      string   `json:"scope"`
	MaxSeconds int      `json:"maxSeconds"`
	Clients    []string `json:"clients"`
}

type Policy struct {
	Revision uint64 `json:"revision"`
	Design   string `json:"design"`
	Rules    []Rule `json:"rules"`
}

func digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	} // Only internal structs with JSON scalar values.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

type Problem struct {
	Subject string `json:"subject,omitempty"`
	Reason  string `json:"reason"`
}

// CompilePolicy projects only physical port IDs and approved client addresses.
// Even an offline preview exposes missing hosts and disconnected paths.
func CompilePolicy(d Design, layout Layout, ports []Port) (Policy, []Problem) {
	p := Policy{Revision: d.Revision, Design: digest(d), Rules: []Rule{}}
	issues := []Problem{}
	for _, path := range layout.Paths {
		r := Rule{Port: path.Link, Scope: path.Scope, MaxSeconds: path.MaxSeconds, VLAN: path.VLAN, Clients: []string{}}
		if up, ok := d.Network.lookup(path.To); ok && up.Kind == "switch" {
			r.Switch = up.ID
			r.Socket = path.Port
		}
		if !path.Ready {
			issues = append(issues, Problem{r.Port, "connect this path through the gateway to a QA SFU"})
		}
		port, ok := findPort(ports, r.Port)
		r.Subnet = port.Subnet
		if ports != nil {
			switch {
			case !ok || !port.Up:
				issues = append(issues, Problem{r.Port, "gateway test port is missing or down"})
			case port.VLAN != r.VLAN:
				issues = append(issues, Problem{r.Port, "VLAN differs from the gateway interface"})
			}
		}
		for _, client := range path.Clients {
			if client.IP == "" {
				if r.Scope == "clients" {
					issues = append(issues, Problem{client.ID, "assign the registered client an IPv4 address"})
				}
				continue
			}
			if ok && !validHost(port.Subnet, client.IP) {
				issues = append(issues, Problem{client.ID, "client is outside its gateway subnet"})
			}
			if r.Scope == "clients" {
				r.Clients = append(r.Clients, client.IP)
			}
		}
		if r.Scope == "clients" && len(path.Clients) == 0 {
			issues = append(issues, Problem{r.Port, "connect at least one registered client"})
		}
		slices.Sort(r.Clients)
		p.Rules = append(p.Rules, r)
	}
	return p, issues
}

func findPort(ports []Port, id string) (Port, bool) {
	for _, p := range ports {
		if p.ID == id {
			return p, true
		}
	}
	return Port{}, false
}

var digestPattern = regexp.MustCompile("^[a-f0-9]{32}$")

func (p Policy) validate() error {
	if p.Revision == 0 || !digestPattern.MatchString(p.Design) || p.Rules == nil || len(p.Rules) > 8 {
		return errors.New("invalid policy header")
	}
	ids := map[string]bool{}
	hosts := map[string]bool{}
	for _, r := range p.Rules {
		n, err := netip.ParsePrefix(r.Subnet)
		if err != nil || !n.Addr().Is4() || !n.Addr().IsPrivate() || n.Masked() != n || n.Bits() < 16 || n.Bits() > 30 ||
			(r.Switch != "" && !portID.MatchString(r.Switch)) || !label(r.Socket, false) || !portID.MatchString(r.Port) || ids[r.Port] || r.VLAN < 0 || r.VLAN > 4094 || !validScope(r.Scope) ||
			r.MaxSeconds < 3 || r.MaxSeconds > 300 || (r.Scope == "clients") != (len(r.Clients) > 0) {
			return errors.New("invalid rule in gateway policy")
		}
		ids[r.Port] = true
		for _, ip := range r.Clients {
			if !validHost(r.Subnet, ip) || hosts[ip] || len(hosts) >= DeviceLimit {
				return errors.New("invalid registered client in policy")
			}
			hosts[ip] = true
		}
	}
	return nil
}

// match is checked independently on both sides of the mTLS channel.
func (p Policy) match(ports []Port) error {
	if err := p.validate(); err != nil {
		return err
	}
	for _, r := range p.Rules {
		v, ok := findPort(ports, r.Port)
		if !ok || !v.Up || v.Subnet != r.Subnet || v.VLAN != r.VLAN {
			return errors.New("gateway port changed or is offline")
		}
	}
	return nil
}

func (p Policy) authorize(target, client string, duration int) error {
	for _, r := range p.Rules {
		if r.Port != target {
			continue
		}
		if r.Scope == "monitor" {
			return errors.New("this segment is monitor-only")
		}
		if duration < 3000 || duration > 1000*r.MaxSeconds {
			return errors.New("run exceeds the segment duration limit")
		}
		if client != "" && !validHost(r.Subnet, client) {
			return errors.New("client is outside its gateway subnet")
		}
		if r.Scope == "clients" && !slices.Contains(r.Clients, client) {
			return errors.New("select a registered client on this segment")
		}
		return nil
	}
	return errors.New("traffic control is disabled on this port")
}

type Receipt struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

type Management struct {
	Access  []physnet.Access `json:"access,omitempty"`
	Applied *Policy          `json:"applied,omitempty"`
	Receipt *Receipt         `json:"receipt,omitempty"`
}

type Configuration struct {
	ID       string `json:"id"`
	Previous string `json:"previous"`
	Policy   Policy `json:"policy"`
}

func (m *Management) fingerprint() string {
	if m == nil || m.Applied == nil {
		return ""
	}
	return digest(m.Applied)
}

func (m *Management) validate() error {
	if m == nil {
		return nil
	}
	if len(m.Access) > 8 {
		return errors.New("too many bridge access ports")
	}
	for _, a := range m.Access {
		if !a.Valid() {
			return errors.New("invalid bridge port")
		}
	}
	if a := m.Receipt; a != nil && (!reportName.MatchString(a.ID) || len(a.Error) > 200) {
		return errors.New("invalid deployment receipt")
	}
	if m.Applied != nil {
		return m.Applied.validate()
	}
	return nil
}
