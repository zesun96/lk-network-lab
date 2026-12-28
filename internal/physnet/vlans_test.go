package physnet

import "testing"

func TestKernelTags(t *testing.T) {
	v, err := parseVLANs([]byte(`[
		{"ifname":"a","linkinfo":{"info_kind":"vlan","info_data":{"id":110}}},
		{"ifname":"b","linkinfo":{"info_kind":"vlan"}},
		{"ifname":"c","linkinfo":{"info_kind":"veth"}}
	]`))
	if err != nil || v["a"] != 110 || v["c"] != 0 || len(v) != 2 {
		t.Fatal(v, err)
	}
	if _, err := parseVLANs([]byte("[]")); err == nil {
		t.Fatal("missing interface state")
	}
}
