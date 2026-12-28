package physnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
)

type bridgeLink struct {
	Name    string `json:"ifname"`
	Parent  string `json:"link"`
	Index   int    `json:"ifindex"`
	Master  string `json:"master"`
	Address string `json:"address"`
	IPs     []struct {
		Scope  string `json:"scope"`
		Family string `json:"family"`
	} `json:"addr_info"`
	Info struct {
		Kind string `json:"info_kind"`
		Data struct {
			ID        int  `json:"id"`
			Filtering int  `json:"vlan_filtering"`
			Default   *int `json:"vlan_default_pvid"`
		} `json:"info_data"`
	} `json:"linkinfo"`
}
type membership struct {
	Name  string `json:"ifname"`
	VLANs []struct {
		ID    int      `json:"vlan"`
		End   int      `json:"vlanEnd"`
		Flags []string `json:"flags"`
	} `json:"vlans"`
}

type portIdentity struct {
	Bridge      string
	BridgeIndex int
	Name        string
	Index       int
	Address     string
}
type accessRecord struct {
	Identity      portIdentity
	Before, After int
}

func (i portIdentity) valid() bool {
	mac, err := net.ParseMAC(i.Address)
	return err == nil && len(mac) == 6 && i.Index > 1 && i.BridgeIndex > 1 && i.Index != i.BridgeIndex && validInterface(i.Name) && validInterface(i.Bridge) && i.Bridge != i.Name
}

func (e *Engine) inspect(ctx context.Context, bridge, name string) (portIdentity, int, error) {
	var zero portIdentity
	var parent, access []bridgeLink
	if err := e.read(ctx, &parent, "ip", "-d", "link", "show", "dev", bridge); err != nil {
		return zero, 0, err
	}
	if len(parent) != 1 || parent[0].Name != bridge || parent[0].Info.Kind != "bridge" || parent[0].Info.Data.Filtering != 1 || parent[0].Info.Data.Default == nil || *parent[0].Info.Data.Default != 0 {
		return zero, 0, errors.New("a VLAN-aware bridge without a default PVID is required")
	}
	if err := e.read(ctx, &access, "ip", "address", "show", "dev", name); err != nil {
		return zero, 0, err
	}
	if len(access) != 1 || access[0].Name != name || access[0].Master != bridge {
		return zero, 0, errors.New("port is outside the local test bridge")
	}
	dev := access[0]
	for _, ip := range dev.IPs {
		if ip.Scope != "link" || ip.Family != "inet6" {
			return zero, 0, errors.New("access port has an L3 address")
		}
	}
	id := portIdentity{bridge, parent[0].Index, name, dev.Index, dev.Address}
	if !id.valid() {
		return zero, 0, errors.New("unknown interface identity")
	}
	var entries []membership
	if err := e.read(ctx, &entries, "bridge", "vlan", "show", "dev", name); err != nil {
		return zero, 0, err
	}
	if entries == nil || len(entries) > 1 || len(entries) == 1 && entries[0].Name != name {
		return zero, 0, errors.New("unrecognized VLAN table")
	}
	if len(entries) == 0 || len(entries[0].VLANs) == 0 {
		return id, 0, nil
	}
	list := entries[0].VLANs
	v := list[0]
	if len(list) != 1 || !validTag(v.ID) || v.End != 0 || len(v.Flags) != 2 || !slices.Contains(v.Flags, "PVID") || !slices.Contains(v.Flags, "Egress Untagged") {
		return zero, 0, errors.New("port must have one untagged access VLAN and no other membership")
	}
	return id, v.ID, nil
}

// Once two APs temporarily share a VLAN, their traffic could bypass all
// routed QA filters. Require isolation on every member of this dedicated
// bridge. Keep this check separate from the unconditional recovery path.
func (e *Engine) isolated(ctx context.Context, id portIdentity) error {
	var ports []struct {
		Name     string `json:"ifname"`
		Index    int    `json:"ifindex"`
		Parent   string `json:"master"`
		Isolated bool   `json:"isolated"`
	}
	if err := e.read(ctx, &ports, "bridge", "-d", "link", "show", "master", id.Bridge); err != nil {
		return err
	}
	found := false
	for _, p := range ports {
		if p.Parent != id.Bridge || !p.Isolated {
			return errors.New("isolate every port on the dedicated QA bridge")
		}
		if p.Name == id.Name && p.Index == id.Index {
			found = true
		}
	}
	if !found {
		return errors.New("cannot verify isolation for the selected access port")
	}
	return nil
}

// Never reconstruct an action from a mutable gateway configuration. The
// journal pins the original bridge, access device, address and VLAN pair.
func (e *Engine) restorePort(ctx context.Context) error {
	path := e.movePath()
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	invalid := errors.New("invalid bridge recovery journal")
	if !st.Mode().IsRegular() || !trusted(st) || st.Size() > 4096 {
		return invalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var r accessRecord
	if json.Unmarshal(data, &r) != nil || !r.Identity.valid() || !validTag(r.Before) || !validTag(r.After) || r.Before == r.After {
		return invalid
	}
	expected, _ := json.Marshal(r)
	if !bytes.Equal(bytes.TrimSpace(data), expected) {
		return invalid
	}
	id, vid, err := e.inspect(ctx, r.Identity.Bridge, r.Identity.Name)
	if err != nil {
		return err
	}
	if id != r.Identity {
		return errors.New("bridge identity changed; local inspection required")
	}
	switch vid {
	case r.Before:
	case 0, r.After:
		if err = e.changePort(ctx, id, vid, r.Before); err != nil {
			return err
		}
	default:
		return errors.New("unrelated VLAN state; local inspection required")
	}
	return os.Remove(path)
}
