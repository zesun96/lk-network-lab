package physnet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"lk-network-lab/internal/scenario"
)

const (
	qaAccess    = "ip -j address show dev access10"
	qaIsolation = "bridge -j -d link show master bridge0"
	qaBridge    = "ip -j -d link show dev bridge0"
	qaVlans     = "bridge -j vlan show dev access10"
)

var testMove = Move{Device: "switch", Port: "P1", From: "a", To: "b", OldVLAN: 110, NewVLAN: 120}

type fakeSwitch struct {
	*fakeLinux
	tag, changes    int
	failAfterDelete bool
}

func (s *fakeSwitch) command(ctx context.Context, tool string, args ...string) ([]byte, error) {
	key := tool + " " + strings.Join(args, " ")
	if _, override := s.reply[key]; override || ctx.Err() != nil {
		return s.fakeLinux.command(ctx, tool, args...)
	}
	switch key {
	case qaVlans:
		if s.tag == 0 {
			return []byte("[]"), nil
		}
		return []byte(fmt.Sprintf(`[{"ifname":"access10","vlans":[{"vlan":%d,"flags":["PVID","Egress Untagged"]}]}]`, s.tag)), nil
	case fmt.Sprintf("bridge vlan del dev access10 vid %d", s.tag):
		s.tag = 0
	case "bridge vlan add dev access10 vid 120 pvid untagged", "bridge vlan add dev access10 vid 110 pvid untagged":
		if s.tag != 0 {
			return nil, errors.New("attempted overlapping VLAN membership")
		}
		if s.failAfterDelete {
			s.failAfterDelete = false
			return nil, errors.New("injected switch failure")
		}
		s.tag = 110
		if args[5] == "120" {
			s.tag = 120
		}
	default:
		return s.fakeLinux.command(ctx, tool, args...)
	}
	s.changes++
	return nil, nil
}

func bridgeFixture(t *testing.T) (*Engine, *fakeSwitch) {
	t.Helper()
	cfg := sample(t)
	cfg.Ports = append(cfg.Ports, Port{ID: "b", Interface: "test.20", Subnet: "10.61.20.0/24"})
	cfg.Bridge = &LinuxBridge{Device: "switch", Interface: "bridge0", Ports: []AccessPort{{Label: "P1", Interface: "access10", Home: "a", Allow: []string{"b"}}}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSwitch{fakeLinux: &fakeLinux{reply: map[string]string{
		"ip -j address show dev test.20":                    `[{"ifindex":4,"ifname":"test.20","flags":["UP"],"addr_info":[{"family":"inet","local":"10.61.20.1","prefixlen":24}]}]`,
		"ip -j -4 route show table all default dev test.20": "[]",
		"tc -j qdisc show dev test.20":                      "[]",
		"ip -j -d link show dev test.10":                    `[{"ifname":"test.10","link":"bridge0","linkinfo":{"info_kind":"vlan","info_data":{"id":110}}}]`,
		"ip -j -d link show dev test.20":                    `[{"ifname":"test.20","link":"bridge0","linkinfo":{"info_kind":"vlan","info_data":{"id":120}}}]`,
		qaIsolation:                                         `[{"ifname":"access10","master":"bridge0","ifindex":6,"isolated":true},{"ifname":"access20","master":"bridge0","ifindex":7,"isolated":true}]`,
		qaBridge:                                            `[{"ifindex":5,"ifname":"bridge0","linkinfo":{"info_kind":"bridge","info_data":{"vlan_filtering":1,"vlan_default_pvid":0}}}]`,
		qaAccess:                                            `[{"ifindex":6,"ifname":"access10","address":"02:00:00:00:00:01","master":"bridge0","addr_info":[]}]`,
	}}, tag: 110}
	e.run = s.command
	return e, s
}

func TestAccessPortRecovery(t *testing.T) {
	e, s := bridgeFixture(t)
	ctx := t.Context()
	if err := e.CheckBridge(ctx); err != nil {
		t.Fatal(err)
	}
	if s.changes != 0 {
		t.Fatal("preflight changed the switch")
	}
	s.failAfterDelete = true
	if err := e.Move(ctx, testMove); err == nil || s.tag != 110 || !e.journalsClear() || e.lock != nil {
		t.Fatal("partial update not rolled back", err)
	}
	if err := e.Move(ctx, testMove); err != nil || s.tag != 120 || e.journalsClear() {
		t.Fatal("move not journaled", err)
	}
	if e.Move(ctx, testMove) == nil || e.Apply(ctx, Target{Port: "a"}, scenario.Profile{}, scenario.Profile{}) == nil || s.tag != 120 {
		t.Fatal("concurrent update accepted")
	}
	if err := e.VerifyMove(ctx); err != nil {
		t.Fatal(err)
	}
	original := s.reply[qaIsolation]
	s.reply[qaIsolation] = strings.ReplaceAll(original, "true", "false")
	if e.VerifyMove(ctx) == nil {
		t.Fatal("isolation loss undetected")
	}
	// Recovery still has to restore the original VLAN if isolation is lost.
	e.release() // Process death leaves only the private journal.
	detached := &Engine{dir: e.dir, run: s.command}
	before := s.changes
	s.tag = 150
	if detached.Clear(ctx) == nil || detached.journalsClear() || s.changes != before {
		t.Fatal("overwrote unrelated VLAN")
	}
	s.tag = 120
	orig := s.reply[qaAccess]
	s.reply[qaAccess] = strings.Replace(orig, ":01", ":02", 1)
	if detached.Clear(ctx) == nil || detached.journalsClear() || s.changes != before {
		t.Fatal("reused interface accepted")
	}
	s.reply[qaAccess] = orig
	if err := detached.Clear(ctx); err != nil || s.tag != 110 || !detached.journalsClear() {
		t.Fatal("journal not recovered", err)
	}
	if err := detached.Clear(ctx); err != nil || s.changes != before+2 {
		t.Fatal("non-idempotent cleanup", err)
	}
}

func TestAccessPortGuards(t *testing.T) {
	e, s := bridgeFixture(t)
	ctx := t.Context()
	for _, change := range []func(*Move){
		func(m *Move) { m.Port = "P2" }, func(m *Move) { m.Device = "other" }, func(m *Move) { m.NewVLAN = 150 }, func(m *Move) { m.To = "c" }, func(m *Move) { m.From = "b" },
	} {
		m := testMove
		change(&m)
		if e.Move(ctx, m) == nil || s.changes != 0 || !e.journalsClear() {
			t.Fatal("accepted unknown binding", m)
		}
	}
	for key, data := range map[string]string{
		qaIsolation:                      strings.Replace(s.reply[qaIsolation], `7,"isolated":true`, `7,"isolated":false`, 1),
		qaBridge:                         strings.Replace(s.reply[qaBridge], `"vlan_filtering":1`, `"vlan_filtering":0`, 1),
		qaAccess:                         strings.Replace(s.reply[qaAccess], "[]", `[{"family":"inet","scope":"global"}]`, 1),
		qaVlans:                          `[{"ifname":"access10","vlans":[{"vlan":110,"flags":["PVID","Egress Untagged"]},{"vlan":120}]}]`,
		"ip -j -d link show dev test.20": `[{"ifname":"test.20","link":"wan","linkinfo":{"info_kind":"vlan","info_data":{"id":120}}}]`,
	} {
		prev, exists := s.reply[key]
		s.reply[key] = data
		if e.CheckBridge(ctx) == nil || e.Move(ctx, testMove) == nil || s.changes != 0 {
			t.Fatal("accepted non-test interface", key)
		}
		if exists {
			s.reply[key] = prev
		} else {
			delete(s.reply, key)
		}
	}
	if err := os.WriteFile(e.movePath(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if e.Move(ctx, testMove) == nil || e.Clear(ctx) == nil || s.changes != 0 || e.journalsClear() {
		t.Fatal("damaged recovery data was ignored")
	}
}

func TestAccessConfiguration(t *testing.T) {
	e, _ := bridgeFixture(t)
	for _, bad := range []AccessPort{
		{"P1", "test.10", "a", []string{"b"}}, {"P1", "bridge0", "a", []string{"b"}},
		{"P1", "access10", "a", []string{"a"}}, {"P2", "access20", "a", []string{"unknown"}},
		{"P1", "access10", "a", nil}, {"P 1", "access10", "a", []string{"b"}},
	} {
		b := LinuxBridge{Device: "switch", Interface: "bridge0", Ports: []AccessPort{bad}}
		if b.validate(e.ports) == nil {
			t.Fatal("unsafe binding", bad)
		}
	}
	e.bridge.Ports = append(e.bridge.Ports, AccessPort{"p1", "access20", "b", []string{"a"}})
	if e.bridge.validate(e.ports) == nil {
		t.Fatal("duplicate port labels")
	}
}
