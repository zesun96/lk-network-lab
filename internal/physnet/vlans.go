package physnet

import (
	"context"
	"encoding/json"
	"errors"
)

// VLANs returns only the kernel tag for each interface. An interface with
// undecodable VLAN data is not reported as an untagged port.
func VLANs(ctx context.Context) (map[string]int, error) {
	b, err := command(ctx, "ip", "-j", "-d", "link", "show")
	if err != nil {
		return nil, err
	}
	return parseVLANs(b)
}

func parseVLANs(b []byte) (map[string]int, error) {
	var links []struct {
		Name string `json:"ifname"`
		Info struct {
			Kind string          `json:"info_kind"`
			Data json.RawMessage `json:"info_data"`
		} `json:"linkinfo"`
	}
	if err := json.Unmarshal(b, &links); err != nil || len(links) == 0 {
		return nil, errors.New("cannot read gateway VLANs")
	}
	out := map[string]int{}
	for _, l := range links {
		id := 0
		if l.Info.Kind == "vlan" {
			var data struct {
				ID int `json:"id"`
			}
			if json.Unmarshal(l.Info.Data, &data) != nil || data.ID < 1 || data.ID > 4094 {
				continue
			}
			id = data.ID
		}
		out[l.Name] = id
	}
	return out, nil
}
