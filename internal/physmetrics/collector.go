// Package physmetrics reads optional local exporters from the gateway's
// administrator-owned configuration. Only reduced, pseudonymous data leaves it.
package physmetrics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

const (
	maxSources  = 16
	maxBytes    = 2 << 20
	maxStations = 128
)

type Config struct {
	Sources    []Source `json:"sources"`
	StationKey string   `json:"stationKey,omitempty"`
}

type Source struct {
	Port      string `json:"port"`
	Kind      string `json:"kind"`
	URL       string `json:"url"`
	Interface string `json:"interface,omitempty"`
	IfIndex   int    `json:"ifIndex,omitempty"`
}

type Reading struct {
	Port     string    `json:"port"`
	Kind     string    `json:"kind"`
	Status   string    `json:"status"`
	At       int64     `json:"at"`
	Count    *int      `json:"count,omitempty"`
	Stations []Station `json:"stations,omitempty"`
	Up       *bool     `json:"up,omitempty"`
	RxBytes  *uint64   `json:"rxBytes,omitempty"`
	TxBytes  *uint64   `json:"txBytes,omitempty"`
	Errors   *uint64   `json:"errors,omitempty"`
	Discards *uint64   `json:"discards,omitempty"`
}

type Station struct {
	ID      string   `json:"id"`
	Signal  *float64 `json:"signal,omitempty"`
	RxKbps  *float64 `json:"rxKbps,omitempty"`
	TxKbps  *float64 `json:"txKbps,omitempty"`
	RxBytes *uint64  `json:"rxBytes,omitempty"`
	TxBytes *uint64  `json:"txBytes,omitempty"`
	Retries *uint64  `json:"retries,omitempty"`
	Failed  *uint64  `json:"failed,omitempty"`
}

type Collector struct {
	client  *http.Client
	sources []Source
	key     []byte
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,47}$`)

func localIP(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && (ip.IsLoopback() || ip.IsPrivate())
}

// Restrict the direct exporter and the switch address reached indirectly
// through snmp_exporter. Do not trust DNS, redirects or environment proxies.
func validSource(s Source) bool {
	if !identifier.MatchString(s.Port) || len(s.URL) > 512 {
		return false
	}
	if s.Kind == "wifi" {
		if !identifier.MatchString(s.Interface) || s.IfIndex != 0 {
			return false
		}
	} else if s.Kind == "switch" {
		if s.Interface == "" {
			if s.IfIndex < 1 || s.IfIndex > 2147483647 {
				return false
			}
		} else if s.IfIndex != 0 || len(s.Interface) > 80 {
			return false
		}
	} else {
		return false
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || !localIP(u.Hostname()) || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.ForceQuery {
		return false
	}
	if u.Port() != "" {
		n, e := strconv.ParseUint(u.Port(), 10, 16)
		if e != nil || n == 0 {
			return false
		}
	} else if u.Host != u.Hostname() {
		return false
	}
	if u.Path == "/metrics" && u.RawQuery == "" {
		return true
	}
	if s.Kind != "switch" || u.Path != "/snmp" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || !localIP(q.Get("target")) || q.Get("module") != "if_mib" {
		return false
	}
	for k, v := range q {
		if len(v) != 1 || k != "target" && k != "module" && (k != "auth" || !identifier.MatchString(v[0])) {
			return false
		}
	}
	return true
}

func New(cfg Config) (*Collector, error) {
	if len(cfg.Sources) > maxSources {
		return nil, errors.New("too many telemetry sources")
	}
	seen := map[[2]string]bool{}
	for i, s := range cfg.Sources {
		id := [2]string{s.Kind, s.Port}
		if seen[id] || !validSource(s) {
			return nil, fmt.Errorf("invalid or duplicate telemetry source %d", i+1)
		}
		seen[id] = true
	}
	key := make([]byte, 32)
	if cfg.StationKey != "" {
		if len(cfg.StationKey) != 64 {
			return nil, errors.New("stationKey must be 32 bytes in hex")
		}
		if _, err := hex.Decode(key, []byte(cfg.StationKey)); err != nil {
			return nil, errors.New("stationKey must be 32 bytes in hex")
		}
	} else {
		rand.Read(key)
	}
	client := &http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: time.Second}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second,
			DisableCompression:  true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10,
		},
	}
	return &Collector{sources: append([]Source(nil), cfg.Sources...), client: client, key: key}, nil
}

type families = map[string]*dto.MetricFamily

func (c *Collector) scrape(ctx context.Context, addr string) families {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "text/plain; version=0.0.4")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return nil
	}
	parser := expfmt.NewTextParser(model.LegacyValidation)
	data, err := parser.TextToMetricFamilies(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return data
}

// Collect preserves config order and fetches each endpoint once per poll.
// Failures are per-source. Never send remote errors, labels or stale samples.
func (c *Collector) Collect(ctx context.Context) []Reading {
	if len(c.sources) == 0 {
		return nil
	}
	byURL := make(map[string][]int)
	for i, s := range c.sources {
		byURL[s.URL] = append(byURL[s.URL], i)
	}
	out := make([]Reading, len(c.sources))
	var wg sync.WaitGroup
	for addr, indices := range byURL {
		wg.Go(func() {
			data := c.scrape(ctx, addr)
			at := time.Now().UnixMilli()
			for _, i := range indices {
				s := c.sources[i]
				var r Reading
				if s.Kind == "wifi" {
					r = wifi(data, s.Interface, c.key)
				} else {
					r = switchPort(data, s)
				}
				if r.Status == "" {
					r.Status = "unavailable"
				}
				r.Kind, r.Port, r.At = s.Kind, s.Port, at
				out[i] = r
			}
		})
	}
	wg.Wait()
	return out
}
