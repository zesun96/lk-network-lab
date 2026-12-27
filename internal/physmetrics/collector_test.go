package physmetrics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func collect(t *testing.T, cfg Config) []Reading {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c.Collect(t.Context())
}
func fixture(t *testing.T, body string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
	t.Cleanup(s.Close)
	return s.URL + "/metrics"
}

func TestNoSources(t *testing.T) {
	if len(collect(t, Config{})) != 0 {
		t.Fatal("telemetry requires explicit sources")
	}
}
func TestRejectUnsafeTargets(t *testing.T) {
	good := Source{Port: "a", Kind: "switch", URL: "https://192.168.55.5:9116/snmp?module=if_mib&target=10.100.0.2&auth=readonly", IfIndex: 1}
	if _, err := New(Config{Sources: []Source{good}}); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{
		"http://8.8.8.8/metrics", "http://some-host.invalid/metrics", "http://169.254.169.254/metrics", "http://[::ffff:192.0.2.1]/metrics",
		"http://127.0.0.1:65536/metrics", "http://127.0.0.1:0/metrics", "http://127.0.0.1/other", "ftp://127.0.0.1/metrics",
		"http://user:pw@192.168.55.5/metrics", "http://127.0.0.1/metrics?token=secret", "http://127.0.0.1/metrics#private",
		"http://127.0.0.1/snmp?module=if_mib&target=8.8.8.8", "http://127.0.0.1/snmp?module=if_mib&target=10.100.0.1&target=8.8.8.8",
		"http://127.0.0.1/snmp?module=if_mib&target=10.100.0.1&community=private", "http://127.0.0.1/snmp?module=if_mib&target=10.100.0.1&auth=%00",
	} {
		s := good
		s.URL = url
		if _, err := New(Config{Sources: []Source{s}}); err == nil || strings.Contains(err.Error(), url) {
			t.Errorf("not safely rejected: %q", url)
		}
	}
	for _, cfg := range []Config{
		{StationKey: "short"},
		{StationKey: strings.Repeat("zz", 32)},
		{Sources: []Source{good, good}},
		{Sources: []Source{{Port: "a", Kind: "wifi", Interface: "wlan0", URL: good.URL}}},
		{Sources: []Source{{Port: "a", Kind: "switch", Interface: "vlan", IfIndex: 1, URL: good.URL}}},
		{Sources: []Source{{Port: "a", Kind: "switch", URL: good.URL}}},
		{Sources: []Source{{Port: "a", Kind: "wifi", URL: "http://192.168.55.5/metrics"}}},
	} {
		if _, err := New(cfg); err == nil {
			t.Error("invalid configuration accepted")
		}
	}
}

func TestStationAssociationAndPrivacy(t *testing.T) {
	a := fixture(t, `# TYPE wifi_stations gauge
wifi_stations{ifname="wlan0"} 1
wifi_station_signal_dbm{ifname="wlan0",mac="02:AB:CD:01:02:03"} -51
wifi_station_transmit_kilobits_per_second{ifname="wlan0",mac="02:AB:CD:01:02:03"} 120000
wifi_station_receive_kilobits_per_second{ifname="wlan0",mac="02:AB:CD:01:02:03"} 56000
wifi_station_transmit_bytes_total{ifname="wlan0",mac="02:AB:CD:01:02:03"} 6000
wifi_station_receive_bytes_total{ifname="wlan0",mac="02:AB:CD:01:02:03"} 0
wifi_station_transmit_retries_total{ifname="wlan0",mac="02:ab:cd:01:02:03"} 3
wifi_station_transmit_failed_total{ifname="wlan0",mac="02:ab:cd:01:02:03"} 0
wifi_station_signal_dbm{ifname="wlan1",mac="02:11:22:33:44:55"} -65
wifi_station_signal_dbm{ifname="wlan0",mac="invalid"} -65
`)
	b := fixture(t, `hostapd_station_flag_assoc{vif="phy1-ap0",station="02:ab:cd:01:02:03",bssid="02:33:41:52:67:38",ssid="PrivateRoom"} 1
hostapd_station_signal_dbm{vif="phy1-ap0",station="02:ab:cd:01:02:03"} -67
hostapd_station_receive_bytes_total{vif="phy1-ap0",station="02:ab:cd:01:02:03"} 4210
hostapd_station_flag_assoc{vif="phy1-ap0",station="02:31:01:02:03:04"} 0
hostapd_station_signal_dbm{vif="phy1-ap0",station="02:31:01:02:03:04"} -81
`)
	cfg := Config{StationKey: strings.Repeat("01", 32), Sources: []Source{{Port: "a", Kind: "wifi", URL: a, Interface: "wlan0"}, {Port: "b", Kind: "wifi", URL: b, Interface: "phy1-ap0"}}}
	out := collect(t, cfg)
	if len(out) != 2 {
		t.Fatal("sources missing")
	}
	for i, r := range out {
		if r.Status != "ok" || r.At == 0 || r.Port != cfg.Sources[i].Port || r.Count == nil || *r.Count != 1 || len(r.Stations) != 1 {
			t.Fatalf("bad stations: %+v", r)
		}
	}
	x, y := out[0].Stations[0], out[1].Stations[0]
	if x.ID != y.ID || !strings.HasPrefix(x.ID, "sta-") || *x.Signal != -51 || *y.Signal != -67 || *x.TxKbps != 120000 || *x.RxKbps != 56000 || *x.TxBytes != 6000 || *x.RxBytes != 0 || *y.RxBytes != 4210 || *x.Retries != 3 || *x.Failed != 0 || y.Failed != nil {
		t.Fatal("unexpected station mapping")
	}
	raw, e := json.Marshal(out)
	if e != nil {
		t.Fatal(e)
	}
	for _, private := range []string{"02:", "PrivateRoom", "wlan0", "phy1-ap0", "127.0.0.1", cfg.StationKey} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatal("sensitive label leaked")
		}
	}
	if collect(t, cfg)[0].Stations[0].ID != x.ID {
		t.Fatal("station ID unstable with explicit key")
	}
	cfg.StationKey = ""
	if collect(t, cfg)[0].Stations[0].ID == x.ID {
		t.Fatal("expected different station ID on key change")
	}
}

func TestSharedSwitchSnapshot(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/snmp" || r.URL.Query().Get("module") != "if_mib" {
			t.Error("unexpected request")
		}
		io.WriteString(w, `# TYPE ifOperStatus gauge
ifOperStatus{ifName="Gi1/0/1",ifIndex="2"} 1
ifHCInOctets{ifName="Gi1/0/1",ifIndex="2"} 1.17e6
ifInOctets{ifName="Gi1/0/1",ifIndex="2"} 7
ifHCOutOctets{ifName="Gi1/0/1",ifIndex="2"} 8400
ifInErrors{ifName="Gi1/0/1",ifIndex="2"} 0
ifOutErrors{ifName="Gi1/0/1",ifIndex="2"} 2
ifInDiscards{ifName="Gi1/0/1",ifIndex="2"} 8
ifOutDiscards{ifName="Gi1/0/1",ifIndex="2"} 2
ifOperStatus{ifName="Gi1/0/2",ifIndex="3"} 2
ifInOctets{ifName="Gi1/0/2",ifIndex="3"} 0
ifOutOctets{ifName="Gi1/0/2",ifIndex="3"} 100
ifOutErrors{ifName="Gi1/0/2",ifIndex="3"} 0
`)
	}))
	defer s.Close()
	url := s.URL + "/snmp?module=if_mib&target=192.168.10.1"
	out := collect(t, Config{Sources: []Source{{Port: "a", Kind: "switch", URL: url, Interface: "Gi1/0/1"}, {Port: "b", Kind: "switch", URL: url, IfIndex: 3}, {Port: "c", Kind: "switch", URL: url, IfIndex: 9}}})
	a, b, c := out[0], out[1], out[2]
	if requests.Load() != 1 || a.At != b.At || a.Status != "ok" || !*a.Up || *a.RxBytes != 1170000 || *a.TxBytes != 8400 || *a.Errors != 2 || *a.Discards != 10 {
		t.Fatalf("unexpected first switch: %+v", a)
	}
	if b.Status != "ok" || *b.Up || *b.RxBytes != 0 || *b.TxBytes != 100 || b.Errors != nil || b.Discards != nil || c.Status != "unavailable" {
		t.Fatal("incorrect switch status")
	}
}

func TestIsolateFailuresAndEmptyRadio(t *testing.T) {
	var attempts atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) > 1 {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/metrics", 302)
	}))
	defer redirect.Close()
	sources := []Source{}
	for i, addr := range []string{redirect.URL + "/metrics", fixture(t, `wifi_stations{`), fixture(t, "wifi_stations{ifname=\"wlan0\"} 4\n"+strings.Repeat(" ", maxBytes)), fixture(t, "wifi_stations{ifname=\"wlan0\"} 0\n")} {
		sources = append(sources, Source{Kind: "wifi", Interface: "wlan0", Port: fmt.Sprint(i), URL: addr})
	}
	out := collect(t, Config{Sources: sources})
	for _, r := range out[:3] {
		if r.Status != "unavailable" || r.Count != nil {
			t.Error("invalid telemetry marked healthy")
		}
	}
	if out[3].Status != "ok" || *out[3].Count != 0 {
		t.Error("failed to distinguish empty AP from unavailable")
	}
}

func TestConcurrentCollectionAndCancellation(t *testing.T) {
	url := fixture(t, "wifi_stations{ifname=\"wlan0\"} 0\n")
	cfg := Config{Sources: []Source{{Kind: "wifi", Interface: "wlan0", Port: "a", URL: url}}}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources[0].URL = "invalid"
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if c.Collect(t.Context())[0].Status != "ok" {
				t.Error("lost snapshot")
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c.Collect(ctx)[0].Status != "unavailable" {
		t.Error("cached stale result")
	}
}

func TestFailedCollectorAndInvalidValues(t *testing.T) {
	addr := fixture(t, `# TYPE wifi_station_transmit_bytes_total counter
wifi_station_transmit_bytes_total{ifname="wlan0",mac="02:00:00:00:00:01"} -1
wifi_station_signal_dbm{ifname="wlan0",mac="02:00:00:00:00:01"} NaN
wifi_station_transmit_kilobits_per_second{ifname="wlan0",mac="02:00:00:00:00:01"} 0
wifi_station_transmit_failed_total{ifname="wlan0",mac="02:00:00:00:00:02"} 99
node_scrape_collector_success{collector="lk_wifi_retries"} 0
hostapd_station_signal_dbm{vif="wlan0",station="02:00:00:00:00:02"} -72
`)
	got := collect(t, Config{Sources: []Source{{Port: "a", Kind: "wifi", URL: addr, Interface: "wlan0"}}})[0]
	if got.Status != "ok" || len(got.Stations) != 1 || *got.Stations[0].Signal != -72 || got.Stations[0].Failed != nil {
		t.Fatal("partial scrape treated as valid")
	}
}

func TestOptionalRadioCollector(t *testing.T) {
	lua, err := exec.LookPath("lua")
	if err != nil {
		t.Skip("optional Lua fixture requires Lua")
	}
	data, err := exec.CommandContext(t.Context(), lua, "testdata/retries.lua").Output()
	if err != nil {
		t.Fatal(err)
	}
	// Normalize the local Lua CLI's Windows console line endings to OpenWrt's.
	url := fixture(t, strings.ReplaceAll(string(data), "\r\n", "\n"))
	out := collect(t, Config{Sources: []Source{{Kind: "wifi", Interface: "wlan0", URL: url, Port: "a"}}})
	if len(out[0].Stations) != 2 {
		t.Fatal("invalid station count")
	}
	var retries, failed uint64
	for _, s := range out[0].Stations {
		if s.Retries != nil {
			retries += *s.Retries
		}
		if s.Failed != nil {
			failed += *s.Failed
		}
	}
	if retries != 7 || failed != 1 {
		t.Error("wrong radio statistics")
	}
}
