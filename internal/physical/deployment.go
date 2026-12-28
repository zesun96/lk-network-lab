package physical

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"lk-network-lab/internal/physnet"
)

type Deployment struct {
	ID        string `json:"id"`
	Revision  uint64 `json:"revision"`
	State     string `json:"state"`
	Requested int64  `json:"requested"`
	Finished  int64  `json:"finished,omitempty"`
	Digest    string `json:"digest"`
	Error     string `json:"error,omitempty"`
}

type deploymentLog struct {
	Pending *Deployment  `json:"pending,omitempty"`
	History []Deployment `json:"history"`
}

type dispatch struct {
	session string
	until   time.Time
	command Configuration
}

type Workspace struct {
	Access []physnet.Access `json:"access,omitempty"`
	Active *Run             `json:"active,omitempty"`
	Design
	Layout
	Saved       int64        `json:"saved"`
	Versions    []Version    `json:"versions"`
	Agent       Agent        `json:"agent"`
	Managed     bool         `json:"managed"`
	Busy        bool         `json:"busy"`
	FromLegacy  bool         `json:"fromLegacy"`
	Policy      Policy       `json:"policy"`
	Applied     *Policy      `json:"applied,omitempty"`
	Problems    []Problem    `json:"problems"`
	Current     bool         `json:"current"`
	Fingerprint string       `json:"fingerprint,omitempty"`
	Pending     *Deployment  `json:"pending,omitempty"`
	Deployments []Deployment `json:"deployments"`
}

func (c *Controller) deploymentPath() string { return filepath.Join(c.dir, "deployments.json") }

func (c *Controller) readDeployments() error {
	if err := readJSON(c.deploymentPath(), &c.deployments); err != nil && !os.IsNotExist(err) {
		return errors.New("invalid deployment history")
	}
	if c.deployments.Pending != nil {
		return c.endDeployment(time.Now(), "unknown", "controller restarted before acknowledgement")
	}
	return nil
}

func (c *Controller) endDeployment(now time.Time, state, msg string) error {
	d := *c.deployments.Pending
	d.State, d.Error, d.Finished = state, msg, now.UnixMilli()
	entries := append([]Deployment{d}, c.deployments.History...)
	log := deploymentLog{History: entries[:min(len(entries), HistoryLimit)]}
	if err := persist(c.deploymentPath(), log); err != nil {
		return errors.New("could not persist deployment receipt")
	}
	c.deployments = log
	c.dispatch = dispatch{}
	return nil
}

func (c *Controller) managementRequired() bool {
	return c.topology.Network != nil || c.management != nil
}

// Authorize only the currently acknowledged design. Changes discovered
// through polling also invalidate previously compiled live jobs.
func (c *Controller) policyReady() bool {
	if !c.managementRequired() {
		return true
	}
	if c.management == nil || c.management.Applied == nil || c.deployments.Pending != nil || c.topology.Network == nil {
		return false
	}
	d := DesignFrom(c.topology)
	if c.management.Applied.Revision != d.Revision {
		return false
	}
	l, err := Analyze(d)
	if err != nil {
		return false
	}
	p, issues := CompilePolicy(d, l, c.agent.Ports)
	return len(issues) == 0 && digest(p) == c.management.fingerprint()
}

func (c *Controller) workspace(now time.Time, proposal *Design) (Workspace, error) {
	d := DesignFrom(c.topology)
	if proposal != nil {
		if proposal.Revision != d.Revision {
			return Workspace{}, errors.New("topology changed, refresh and try again")
		}
		d = *proposal
	}
	layout, err := Analyze(d)
	if err != nil {
		return Workspace{}, err
	}
	w := Workspace{
		Design: d, Layout: layout, Saved: c.saved, Agent: c.agent, Managed: c.management != nil, Busy: c.active != nil,
		FromLegacy: c.topology.Network == nil, Versions: []Version{}, Pending: c.deployments.Pending,
		Deployments: append([]Deployment{}, c.deployments.History...),
	}
	for _, v := range c.versions {
		w.Versions = append(w.Versions, Version{v.Revision, v.Saved, len(v.Network.Devices), len(v.Network.Connections)})
	}
	w.Agent.Online = now.Sub(c.last) < Lease
	if c.active != nil {
		run := c.active.Run
		w.Active = &run
	}
	var ports []Port
	if w.Agent.Online && w.Managed {
		ports = w.Agent.Ports
		w.Access = c.management.Access
	}
	w.Policy, w.Problems = CompilePolicy(d, layout, ports)
	if w.Managed {
		w.Applied = c.management.Applied
	}
	w.Current = proposal == nil && w.Agent.Online && !w.FromLegacy && w.Managed && c.policyReady()
	if proposal == nil && w.Agent.Online && w.Managed && !w.FromLegacy && !w.Current &&
		w.Agent.Enabled && !w.Busy && !c.callBusy() && w.Pending == nil && len(w.Problems) == 0 {
		w.Fingerprint = digest([]any{c.session, c.management.fingerprint(), w.Policy})
	}
	return w, nil
}

func (c *Controller) Workspace(proposal *Design) (Workspace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.advance(now)
	return c.workspace(now, proposal)
}

type Publish struct {
	Revision    uint64 `json:"revision"`
	Fingerprint string `json:"fingerprint"`
	Confirm     bool   `json:"confirm"`
}

func (c *Controller) Publish(q Publish) (Deployment, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.advance(now)
	w, err := c.workspace(now, nil)
	if err != nil {
		return Deployment{}, err
	}
	if c.closed || !q.Confirm || w.Revision != q.Revision || q.Fingerprint == "" || q.Fingerprint != w.Fingerprint {
		return Deployment{}, errors.New("review the saved configuration and confirm on the connected gateway")
	}
	var id [12]byte
	rand.Read(id[:])
	d := Deployment{ID: hex.EncodeToString(id[:]), Revision: w.Revision, Requested: now.UnixMilli(), State: "pending", Digest: digest(w.Policy)}
	log := deploymentLog{Pending: &d, History: c.deployments.History}
	if err := persist(c.deploymentPath(), log); err != nil {
		return Deployment{}, errors.New("could not save deployment")
	}
	c.deployments = log
	c.dispatch = dispatch{session: c.session, until: now.Add(2 * Lease), command: Configuration{ID: d.ID, Previous: c.management.fingerprint(), Policy: w.Policy}}
	return d, nil
}

// Repeated deliveries are idempotent. Never resend a pending command to
// another boot, after a restart, or against a different running policy.
func (c *Controller) configure(now time.Time, h Hello, d *Directive) error {
	job := c.deployments.Pending
	if job == nil {
		return nil
	}
	m := h.Management
	if m == nil || c.dispatch.session != h.Session || !h.Enabled || h.RunID != "" {
		return c.endDeployment(now, "unknown", "gateway session or operating mode changed")
	}
	if m.Receipt != nil && m.Receipt.ID == job.ID {
		if m.Receipt.Error != "" {
			return c.endDeployment(now, "failed", m.Receipt.Error)
		}
		if m.fingerprint() != job.Digest {
			return c.endDeployment(now, "failed", "gateway reported a different configuration")
		}
		return c.endDeployment(now, "applied", "")
	}
	cmd := c.dispatch.command
	if m.fingerprint() != cmd.Previous || cmd.Policy.match(h.Ports) != nil {
		return c.endDeployment(now, "unknown", "gateway configuration or ports changed")
	}
	d.Configure = &cmd
	return nil
}

// Ports in a signed request are local aliases. Check the policy once more
// on the gateway before allowing even a previously authorized work item.
func allowedWork(w Work, m *Management, ports []Port) error {
	if m == nil {
		if w.Policy != "" || w.Move != nil {
			return errors.New("management is disabled")
		}
		return nil
	}
	if m.Applied == nil || m.fingerprint() != w.Policy {
		return errors.New("configuration has not been applied")
	}
	if err := m.Applied.match(ports); err != nil {
		return err
	}
	if w.Move != nil {
		if w.Target != w.Move.From || w.Client != "" || len(w.Steps) != 0 {
			return errors.New("invalid switch job")
		}
		return m.authorizeMove(*w.Move, w.Duration)
	}
	return m.Applied.authorize(w.Target, w.Client, w.Duration)
}

func (c *Controller) authorization(target, client string, duration int) error {
	if !c.managementRequired() {
		return nil
	}
	if !c.policyReady() {
		return errors.New("deploy the current device configuration before live tests")
	}
	return c.management.Applied.authorize(target, client, duration)
}
