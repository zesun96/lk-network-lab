package physical

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DeviceLimit  = 512
	VersionLimit = 20
)

// Devices are inventory entries. An address never authorizes a connection.
// Positions are optional and expressed in the editor's layout coordinates.
type Device struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Model    string    `json:"model,omitempty"`
	IP       string    `json:"ip,omitempty"`
	SSID     string    `json:"ssid,omitempty"`
	Notes    string    `json:"notes,omitempty"`
	Position *Position `json:"position,omitempty"`
}

type Position struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// A cable points from a device toward its upstream neighbour. Port is the
// receiving port. A link ID marks the boundary of one controlled segment.
type Cable struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Outlet     string `json:"outlet,omitempty"`
	Port       string `json:"port,omitempty"`
	Link       string `json:"link,omitempty"`
	VLAN       int    `json:"vlan,omitempty"`
	Scope      string `json:"scope,omitempty"`
	MaxSeconds int    `json:"maxSeconds,omitempty"`
}

type Network struct {
	Devices     []Device `json:"devices"`
	Connections []Cable  `json:"connections"`
}

type Design struct {
	Revision uint64  `json:"revision"`
	Mode     string  `json:"mode"`
	Network  Network `json:"network"`
}

type Client struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
}

type Path struct {
	Cable
	Trail   []string `json:"trail"`
	Clients []Client `json:"clients"`
	Ready   bool     `json:"ready"`
}

type Layout struct {
	Topology Topology `json:"-"`
	Paths    []Path   `json:"paths"`
	Unmapped []string `json:"unmapped"`
}

// DesignFrom preserves legacy labels and port IDs until an explicit edit.
// Opening the device page never writes to disk or changes a live mapping.
func DesignFrom(t Topology) Design {
	d := Design{Revision: t.Revision, Mode: t.Mode}
	if t.Network != nil {
		d.Network = *t.Network
		return d
	}
	n := &d.Network
	n.Devices = []Device{{ID: "gateway", Kind: "gateway", Name: t.Gateway}, {ID: "sfu", Kind: "sfu", Name: "QA SFU"}}
	n.Connections = []Cable{{From: "gateway", To: "sfu", Outlet: "WAN"}}
	upstream := "gateway"
	if t.Mode != "direct" {
		upstream = "switch"
		name := t.Switch
		if name == "" {
			name = "Lab switch"
		}
		n.Devices = append(n.Devices, Device{ID: "switch", Kind: "switch", Name: name})
		n.Connections = append(n.Connections, Cable{From: upstream, To: "gateway"})
	}
	used := map[string]bool{}
	for i, l := range t.Links {
		kind := "ap"
		if t.Mode == "routers" {
			kind = "router"
		}
		id := fmt.Sprintf("%s-%d", kind, i+1)
		n.Devices = append(n.Devices, Device{ID: id, Kind: kind, Name: l.Name, SSID: l.SSID})
		port := l.Port
		// Old labels could repeat. Never silently assign a different socket.
		if used[portKey(port)] {
			port = ""
		}
		used[portKey(port)] = true
		n.Connections = append(n.Connections, Cable{From: id, To: upstream, Port: port, Link: l.ID, VLAN: l.VLAN, Scope: "all", MaxSeconds: 300})
	}
	return d
}

func portKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func validKind(kind string) bool {
	switch kind {
	case "client", "ap", "router", "switch", "gateway", "sfu":
		return true
	}
	return false
}

func canConnect(from, to string) bool {
	switch from {
	case "client":
		return to == "ap" || to == "router" || to == "switch" || to == "gateway"
	case "ap":
		return to == "router" || to == "switch" || to == "gateway"
	case "router", "switch":
		return to == "switch" || to == "gateway"
	case "gateway":
		return to == "sfu"
	}
	return false
}

func validScope(scope string) bool { return scope == "monitor" || scope == "clients" || scope == "all" }

func (d Device) validate() error {
	if !portID.MatchString(d.ID) || !validKind(d.Kind) || !label(d.Name, true) || !label(d.Model, false) ||
		!label(d.SSID, false) || utf8.RuneCountInString(d.Notes) > 512 || strings.IndexFunc(d.Notes, unicode.IsControl) >= 0 {
		return errors.New("invalid device ID, type or label")
	}
	if d.SSID != "" && d.Kind != "ap" && d.Kind != "router" {
		return errors.New("only an AP or router can advertise an SSID")
	}
	if d.IP != "" && !validClient(d.IP) {
		return errors.New("use a private IPv4 address or leave the device address empty")
	}
	if p := d.Position; p != nil && (p.X < 0 || p.Y < 0 || p.X > 150000 || p.Y > 150000) {
		return errors.New("invalid device position")
	}
	return nil
}

// Analyze produces both the paths shown to the operator and the projection
// used by traffic replay. Disconnected equipment is a valid inventory state.
func Analyze(d Design) (Layout, error) {
	n := d.Network
	t := Topology{Revision: d.Revision, Mode: d.Mode, Network: &n, Links: []Link{}}
	out := Layout{Paths: []Path{}, Unmapped: []string{}}
	if !validMode(d.Mode) || n.Devices == nil || n.Connections == nil || len(n.Devices) > DeviceLimit || len(n.Connections) > DeviceLimit {
		return out, errors.New("invalid wiring mode or missing or oversized device list")
	}
	nodes := map[string]Device{}
	ips := map[string]bool{}
	for _, dev := range n.Devices {
		if err := dev.validate(); err != nil {
			return out, err
		}
		if _, exists := nodes[dev.ID]; exists {
			return out, errors.New("device IDs must be unique")
		}
		if dev.IP != "" && ips[dev.IP] {
			return out, errors.New("device IPv4 addresses must be unique")
		}
		if dev.Kind == "gateway" {
			if t.Gateway != "" {
				return out, errors.New("only one gateway can manage this lab")
			}
			t.Gateway = dev.Name
		}
		if dev.Kind == "switch" && t.Switch == "" {
			t.Switch = dev.Name
		}
		nodes[dev.ID] = dev
		ips[dev.IP] = true
	}
	up := map[string]Cable{}
	sockets := map[string]bool{}
	index := map[string]int{}
	addSocket := func(device, port string) bool {
		if port == "" {
			return true
		}
		key := device + "/" + portKey(port)
		if strings.TrimSpace(port) == "" || sockets[key] {
			return false
		}
		sockets[key] = true
		return true
	}
	for _, c := range n.Connections {
		a, b := nodes[c.From], nodes[c.To]
		if a.ID == "" || b.ID == "" || a.ID == b.ID || !canConnect(a.Kind, b.Kind) {
			return out, errors.New("invalid upstream device or connection")
		}
		if _, found := up[c.From]; found {
			return out, errors.New("a device can have only one upstream connection")
		}
		if !label(c.Port, false) || !label(c.Outlet, false) || !addSocket(c.To, c.Port) || !addSocket(c.From, c.Outlet) {
			return out, errors.New("port label is invalid or already connected")
		}
		up[c.From] = c
		if c.Link == "" {
			if c.VLAN != 0 || c.Scope != "" || c.MaxSeconds != 0 {
				return out, errors.New("set a gateway port ID before adding a policy or VLAN")
			}
			continue
		}
		if b.Kind != "switch" && b.Kind != "gateway" {
			return out, errors.New("bind traffic only on a switch or gateway access port")
		}
		if !portID.MatchString(c.Link) || c.VLAN < 0 || c.VLAN > 4094 || !validScope(c.Scope) || c.MaxSeconds < 3 || c.MaxSeconds > 300 {
			return out, errors.New("invalid gateway port, VLAN, scope or duration limit")
		}
		if _, found := index[c.Link]; found || len(index) >= 8 {
			return out, errors.New("use up to eight distinct gateway port IDs")
		}
		index[c.Link] = len(out.Paths)
		out.Paths = append(out.Paths, Path{Cable: c, Clients: []Client{}})
		t.Links = append(t.Links, Link{ID: c.Link, Name: a.Name, SSID: a.SSID, Port: c.Port, VLAN: c.VLAN})
	}
	// Resolve suffixes once. This also rejects cycles among unbound switches.
	type route struct {
		next, link string
		ready      bool
	}
	routes := map[string]route{}
	visiting := map[string]bool{}
	var walk func(string) (route, error)
	walk = func(id string) (route, error) {
		if r, ok := routes[id]; ok {
			return r, nil
		}
		if visiting[id] {
			return route{}, errors.New("network connections cannot form a loop")
		}
		visiting[id] = true
		node := nodes[id]
		c, hasParent := up[id]
		r := route{ready: node.Kind == "sfu"}
		if hasParent {
			parent, err := walk(c.To)
			if err != nil {
				return r, err
			}
			r = parent
			r.next = c.To
			if c.Link != "" {
				if r.link != "" {
					return r, errors.New("a path cannot cross two traffic control points")
				}
				r.link = c.Link
			}
		}
		visiting[id] = false
		routes[id] = r
		return r, nil
	}
	for _, dev := range n.Devices {
		r, err := walk(dev.ID)
		if err != nil {
			return out, err
		}
		if r.link != "" {
			p := &out.Paths[index[r.link]]
			if p.From == dev.ID {
				p.Ready = r.ready
				for id := dev.ID; id != ""; id = routes[id].next {
					p.Trail = append(p.Trail, id)
				}
			}
			if dev.Kind == "client" {
				p.Clients = append(p.Clients, Client{dev.ID, dev.Name, dev.IP})
			}
		}
		if !r.ready || r.link == "" && (dev.Kind == "ap" || dev.Kind == "router" || dev.Kind == "client") {
			out.Unmapped = append(out.Unmapped, dev.ID)
		}
	}
	out.Topology = t
	return out, nil
}

func (n Network) lookup(id string) (Device, bool) {
	for _, d := range n.Devices {
		if d.ID == id {
			return d, true
		}
	}
	return Device{}, false
}

// EditDevice builds a replacement design without mutating previously saved
// layouts. Removing connected equipment requires explicit cable removal.
func EditDevice(d Design, id, action string, dev Device, detach bool) (Design, error) {
	n := &d.Network
	i := slices.IndexFunc(n.Devices, func(v Device) bool { return v.ID == id })
	switch action {
	case "add":
		if i >= 0 || id != dev.ID {
			return d, errors.New("device IDs must be unique")
		}
		n.Devices = append(slices.Clone(n.Devices), dev)
	case "edit":
		if i < 0 || id != dev.ID {
			return d, errors.New("device not found or ID changed")
		}
		n.Devices = slices.Clone(n.Devices)
		n.Devices[i] = dev
	case "delete":
		if i < 0 {
			return d, errors.New("device not found or ID changed")
		}
		before := len(n.Connections)
		n.Connections = slices.Clone(n.Connections)
		n.Connections = slices.DeleteFunc(n.Connections, func(c Cable) bool { return c.From == id || c.To == id })
		if !detach && len(n.Connections) < before {
			return d, errors.New("disconnect this device before removing it")
		}
		n.Devices = slices.Delete(slices.Clone(n.Devices), i, i+1)
	default:
		return d, errors.New("unknown device action")
	}
	return d, nil
}

func validHost(subnet, client string) bool {
	netw, err := netip.ParsePrefix(subnet)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(client)
	return err == nil && netw.Contains(ip) && ip != netw.Addr() && netw.Contains(ip.Next())
}
