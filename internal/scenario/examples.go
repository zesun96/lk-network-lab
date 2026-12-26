package scenario

func Bool(v bool) *bool { return &v }

func Base(name string, duration int) Plan {
	return Plan{Version: 1, Name: name, Duration: duration, Seed: 42,
		Peers: []Peer{{ID: "sender", Role: "publisher", Path: []string{"studio"}}, {ID: "viewer", Role: "subscriber", Path: []string{"wifi"}}},
		Links: []Link{{ID: "studio"}, {ID: "wifi"}}, Timeline: []Change{}}
}

func Presets() []Plan {
	clean := Base("Baseline", 12000)
	weak := Base("Burst loss and recovery", 24000)
	weak.Timeline = []Change{
		{At: 4000, Link: "wifi", Down: &Profile{Delay: 65, Jitter: 12, Loss: 3, Burst: 2}},
		{At: 10000, Link: "wifi", Down: &Profile{Delay: 120, Jitter: 35, Loss: 9, Burst: 4, Rate: 400, Queue: 220}},
		{At: 17000, Link: "wifi", Down: &Profile{}},
	}
	signal := Base("Signaling partition", 23000)
	signal.Timeline = []Change{{At: 5000, Link: "wifi", Signal: Bool(true)}, {At: 9000, Link: "wifi", Signal: Bool(false)}}
	outage := Base("Offline and reconnect", 36000)
	outage.Timeline = []Change{
		{At: 4000, Link: "wifi", Up: &Profile{Block: true}, Down: &Profile{Block: true}, Signal: Bool(true)},
		{At: 12500, Link: "wifi", Up: &Profile{}, Down: &Profile{}, Signal: Bool(false)},
	}
	shared := Base("Shared branch bottleneck", 25000)
	shared.Peers[1].Path = []string{"wifi", "branch"}
	shared.Peers = append(shared.Peers, Peer{"colleague", "subscriber", []string{"ethernet", "branch"}}, Peer{"control", "subscriber", []string{"independent"}})
	shared.Links = append(shared.Links, Link{ID: "ethernet"}, Link{ID: "branch"}, Link{ID: "independent"})
	shared.Timeline = []Change{{At: 4500, Link: "branch", Down: &Profile{Rate: 400, Delay: 50, Queue: 240}}, {At: 16000, Link: "branch", Down: &Profile{}}}
	handoff := Base("Path change and UDP rebinding", 30000)
	handoff.Links = append(handoff.Links, Link{ID: "cellular", Up: Profile{Delay: 40}, Down: Profile{Delay: 65, Jitter: 8, Rate: 1600}})
	handoff.Timeline = []Change{
		{At: 4000, Link: "wifi", Down: &Profile{Loss: 10, Burst: 4, Delay: 80, Jitter: 15}},
		{At: 8500, Link: "wifi", Up: &Profile{Block: true}, Down: &Profile{Block: true}},
		{At: 11000, Peer: "viewer", Path: []string{"cellular"}, Rebind: true},
	}
	one := Base("One-way media partition", 22000)
	one.Timeline = []Change{{At: 4000, Link: "wifi", Down: &Profile{Block: true}}, {At: 9000, Link: "wifi", Down: &Profile{}}}
	full := Base("SDK full reconnect", 20000)
	full.Timeline = []Change{{At: 5000, Peer: "viewer", Action: "full-reconnect"}}
	return []Plan{weak, clean, one, signal, outage, shared, handoff, full}
}
