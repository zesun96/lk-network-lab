package physical

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"lk-network-lab/internal/physnet"
)

func (g *Gateway) management() (*Management, error) {
	if !g.cfg.Managed {
		return nil, nil
	}
	m := &Management{Access: g.cfg.Network.Bridge.Access()}
	var policy Policy
	if err := readJSON(filepath.Join(g.cfg.Network.StateDir, "policy.json"), &policy); err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, errors.New("cannot load the saved gateway policy")
	}
	if err := policy.validate(); err != nil {
		return nil, err
	}
	m.Applied = &policy
	return m, nil
}

func (g *Gateway) annotate(ctx context.Context, ports []Port) {
	bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	vlans, _ := physnet.VLANs(bounded)
	for i, local := range g.cfg.Network.Ports {
		vlan, known := vlans[local.Interface]
		ports[i].VLAN = vlan
		ports[i].Up = ports[i].Up && known
	}
}

// A new configuration can only narrow the capabilities of the local file.
// Commands and URLs never enter this path. No media is changed on publish.
func (g *Gateway) install(ctx context.Context, m *Management, cmd Configuration, ports []Port) {
	if !g.cfg.Enabled || !g.cfg.Managed || m == nil || !reportName.MatchString(cmd.ID) {
		return
	}
	if m.Receipt != nil && m.Receipt.ID == cmd.ID {
		return
	}
	r := &Receipt{ID: cmd.ID}
	m.Receipt = r
	if cmd.Previous != m.fingerprint() {
		r.Error = "gateway configuration changed"
		return
	}
	if err := cmd.Policy.match(ports); err != nil {
		r.Error = err.Error()
		return
	}
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, rule := range cmd.Policy.Rules {
		if err := g.engine.Check(bounded, physnet.Target{Port: rule.Port}); err != nil {
			log.Printf("configuration preflight %s: %v", rule.Port, err)
			r.Error = "gateway port preflight failed"
			return
		}
	}
	if bounded.Err() != nil || persist(filepath.Join(g.cfg.Network.StateDir, "policy.json"), cmd.Policy) != nil {
		r.Error = "could not store the gateway policy"
		return
	}
	m.Applied = &cmd.Policy
}
