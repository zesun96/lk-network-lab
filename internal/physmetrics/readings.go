package physmetrics

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"sort"
	"strconv"

	dto "github.com/prometheus/client_model/go"
)

func label(m *dto.Metric, name string) string {
	for _, p := range m.GetLabel() {
		if p.GetName() == name {
			return p.GetValue()
		}
	}
	return ""
}

func value(m *dto.Metric) *float64 {
	var n *float64
	switch {
	case m.Gauge != nil:
		n = m.Gauge.Value
	case m.Counter != nil:
		n = m.Counter.Value
	case m.Untyped != nil:
		n = m.Untyped.Value
	}
	if n == nil || math.IsNaN(*n) || math.IsInf(*n, 0) {
		return nil
	}
	return n
}

func count(n *float64) *uint64 {
	if n == nil || *n < 0 || *n >= 1<<64 || *n != math.Trunc(*n) {
		return nil
	}
	v := uint64(*n)
	return &v
}

func sum(a, b *uint64) *uint64 {
	if a == nil || b == nil || *a > math.MaxUint64-*b {
		return nil
	}
	v := *a + *b
	return &v
}

func switchPort(data families, s Source) Reading {
	// Reject ambiguous ifName matches, and never add 32-bit fallback counters
	// to the high-capacity counters for the same directions.
	fields := map[string]*uint64{}
	index := strconv.Itoa(s.IfIndex)
	for _, name := range []string{"ifOperStatus", "ifHCInOctets", "ifHCOutOctets", "ifInOctets", "ifOutOctets", "ifInErrors", "ifOutErrors", "ifInDiscards", "ifOutDiscards"} {
		for _, m := range data[name].GetMetric() {
			if s.IfIndex != 0 && label(m, "ifIndex") != index || s.Interface != "" && label(m, "ifName") != s.Interface {
				continue
			}
			if _, found := fields[name]; found {
				return Reading{}
			}
			fields[name] = count(value(m))
		}
	}
	r := Reading{
		RxBytes: fields["ifHCInOctets"], TxBytes: fields["ifHCOutOctets"],
		Errors:   sum(fields["ifInErrors"], fields["ifOutErrors"]),
		Discards: sum(fields["ifInDiscards"], fields["ifOutDiscards"]),
	}
	if r.RxBytes == nil {
		r.RxBytes = fields["ifInOctets"]
	}
	if r.TxBytes == nil {
		r.TxBytes = fields["ifOutOctets"]
	}
	if op := fields["ifOperStatus"]; op != nil && *op >= 1 && *op <= 7 && *op != 4 {
		up := *op == 1
		r.Up = &up
	}
	if r.Up != nil || r.RxBytes != nil || r.TxBytes != nil || r.Errors != nil || r.Discards != nil {
		r.Status = "ok"
	}
	return r
}

func stationID(key []byte, address string) string {
	mac, err := net.ParseMAC(address)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	h := hmac.New(sha256.New, key)
	h.Write(mac)
	return "sta-" + hex.EncodeToString(h.Sum(nil)[:8])
}

func (st *Station) apply(field string, n *float64) bool {
	switch field {
	case "flag_assoc":
		return *n == 1
	case "signal_dbm":
		if *n >= 0 || *n < -150 {
			return false
		}
		st.Signal = n
	case "receive_kilobits_per_second", "transmit_kilobits_per_second":
		if *n <= 0 {
			return false
		}
		if field == "receive_kilobits_per_second" {
			st.RxKbps = n
		} else {
			st.TxKbps = n
		}
	default:
		c := count(n)
		if c == nil {
			return false
		}
		switch field {
		case "receive_bytes_total":
			st.RxBytes = c
		case "transmit_bytes_total":
			st.TxBytes = c
		case "transmit_retries_total":
			st.Retries = c
		case "transmit_failed_total":
			st.Failed = c
		default:
			return false
		}
	}
	return true
}

func wifi(data families, device string, key []byte) Reading {
	var r Reading
	// A Lua collector can print some metrics before it fails. Discard partial
	// results without losing the other collectors on the same endpoint.
	failed := map[string]bool{}
	for _, m := range data["node_scrape_collector_success"].GetMetric() {
		if n := value(m); n == nil || *n != 1 {
			failed[label(m, "collector")] = true
		}
	}
	if !failed["wifi_stations"] {
		for _, m := range data["wifi_stations"].GetMetric() {
			if label(m, "ifname") != device {
				continue
			}
			if n := count(value(m)); n != nil && *n <= 65535 {
				v := int(*n)
				r.Count = &v
			}
		}
	}
	// OpenWrt's wifi_stations collector names the interface ifname and the
	// station mac. Its hostapd_stations collector uses vif and station.
	stations := map[string]*Station{}
	disconnected := map[string]bool{}
	for _, src := range []struct {
		prefix, iface, addr, collector string
		fields                         []string
	}{
		{"hostapd_station_", "vif", "station", "hostapd_stations", []string{
			"flag_assoc", "signal_dbm", "receive_bytes_total", "transmit_bytes_total",
		}},
		{"wifi_station_", "ifname", "mac", "wifi_stations", []string{
			"signal_dbm", "receive_kilobits_per_second", "transmit_kilobits_per_second",
			"receive_bytes_total", "transmit_bytes_total",
		}},
		{"wifi_station_", "ifname", "mac", "lk_wifi_retries", []string{
			"transmit_retries_total", "transmit_failed_total",
		}},
	} {
		if failed[src.collector] {
			continue
		}
		for _, field := range src.fields {
			for _, m := range data[src.prefix+field].GetMetric() {
				if label(m, src.iface) != device {
					continue
				}
				id := stationID(key, label(m, src.addr))
				n := value(m)
				if n == nil || id == "" {
					continue
				}
				if field == "flag_assoc" && *n == 0 {
					disconnected[id] = true
					continue
				}
				st := stations[id]
				if st == nil {
					st = &Station{ID: id}
				}
				if !st.apply(field, n) {
					continue
				}
				stations[id] = st
			}
		}
	}
	for id, st := range stations {
		if !disconnected[id] {
			r.Stations = append(r.Stations, *st)
		}
	}
	sort.Slice(r.Stations, func(i, j int) bool { return r.Stations[i].ID < r.Stations[j].ID })
	if r.Count == nil && (len(r.Stations) > 0 || len(disconnected) > 0) {
		n := len(r.Stations)
		r.Count = &n
	}
	if len(r.Stations) > maxStations {
		r.Stations = r.Stations[:maxStations]
	}
	if r.Count != nil {
		r.Status = "ok"
	}
	return r
}
