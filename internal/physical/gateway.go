package physical

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lk-network-lab/internal/physmetrics"
	"lk-network-lab/internal/physnet"
)

type Gateway struct {
	cfg       GatewayConfig
	client    *http.Client
	engine    shaper
	collector *physmetrics.Collector
}

func LoadGateway(dir, state string) (*Gateway, error) {
	var cfg GatewayConfig
	if err := readJSON(filepath.Join(dir, "gateway.json"), &cfg); err != nil {
		return nil, err
	}
	addr, ok := strings.CutPrefix(cfg.Controller, "https://")
	if _, err := privateAddress(addr); !ok || err != nil {
		return nil, errors.New("expected a private HTTPS controller address and port")
	}
	cfg.Network.StateDir = state
	if state == "" || len(cfg.Network.Ports) > 8 {
		return nil, errors.New("provide a gateway state directory and up to 8 local ports")
	}
	allowed := map[string]bool{}
	for _, p := range cfg.Network.Ports {
		if !portID.MatchString(p.ID) {
			return nil, errors.New("invalid gateway port ID")
		}
		allowed[p.ID] = true
	}
	for _, s := range cfg.Metrics.Sources {
		if !allowed[s.Port] {
			return nil, errors.New("measurement source references an unknown port")
		}
	}
	if cfg.Network.Bridge != nil && !cfg.Managed {
		return nil, errors.New("access ports require managed mode")
	}
	engine, err := physnet.New(cfg.Network)
	if err != nil {
		return nil, err
	}
	collector, err := physmetrics.New(cfg.Metrics)
	if err != nil {
		return nil, err
	}
	identity, err := identity(dir, false)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 2500 * time.Millisecond, Transport: &http.Transport{TLSClientConfig: identity, IdleConnTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Gateway{cfg: cfg, client: client, engine: engine, collector: collector}, nil
}

func (g *Gateway) Check(ctx context.Context) error {
	for _, p := range g.cfg.Network.Ports {
		if err := g.engine.Check(ctx, physnet.Target{Port: p.ID}); err != nil {
			return fmt.Errorf("port %s: %w", p.ID, err)
		}
	}
	if b, ok := g.engine.(interface{ CheckBridge(context.Context) error }); ok {
		return b.CheckBridge(ctx)
	}
	return nil
}

func (g *Gateway) Clear() error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	return g.engine.Clear(ctx)
}

func (g *Gateway) sync(ctx context.Context, h Hello) (Directive, error) {
	var d Directive
	data, err := json.Marshal(h)
	if err != nil {
		return d, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", g.cfg.Controller+"/v1/sync", bytes.NewReader(data))
	if err != nil {
		return d, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Lab-Burst-Model", "gemodel")
	// Optional headers preserve compatibility with strict v1 JSON decoders.
	if h.Control != nil {
		req.Header.Set("X-Lab-Sync-Ms", strconv.FormatUint(uint64(h.Control.Elapsed), 10))
		req.Header.Set("X-Lab-Sync-Failures", strconv.FormatUint(uint64(h.Control.Failures), 10))
	}
	res, err := g.client.Do(req)
	if err != nil {
		return d, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return d, fmt.Errorf("controller returned HTTP %d", res.StatusCode)
	}
	err = decode(io.LimitReader(res.Body, 1<<20), &d)
	return d, err
}

// /proc/net/dev follows the process network namespace even if the
// supervisor's sysfs mount still describes the parent namespace.
func traffic(data []byte) map[string][2]uint64 {
	out := map[string][2]uint64{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		name, raw, ok := strings.Cut(string(line), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(raw)
		if len(fields) < 16 {
			continue
		}
		rx, e1 := strconv.ParseUint(fields[0], 10, 64)
		tx, e2 := strconv.ParseUint(fields[8], 10, 64)
		if e1 == nil && e2 == nil {
			out[strings.TrimSpace(name)] = [2]uint64{rx, tx}
		}
	}
	return out
}
func rates(p, prev Port, delta time.Duration) Port {
	if !p.Up || !prev.Up || delta <= 0 || p.ID != prev.ID {
		return p
	}
	if p.Rx >= prev.Rx {
		p.RxBps = uint64(float64(p.Rx-prev.Rx) * 8 / delta.Seconds())
	}
	if p.Tx >= prev.Tx {
		p.TxBps = uint64(float64(p.Tx-prev.Tx) * 8 / delta.Seconds())
	}
	return p
}

func (g *Gateway) inventory(before []Port, delta time.Duration) []Port {
	data, _ := os.ReadFile("/proc/net/dev")
	counters := traffic(data)
	out := make([]Port, len(g.cfg.Network.Ports))
	for i, cfg := range g.cfg.Network.Ports {
		p := Port{ID: cfg.ID, Subnet: cfg.Subnet}
		iface, err := net.InterfaceByName(cfg.Interface)
		values, ok := counters[cfg.Interface]
		if err == nil && ok && iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagRunning != 0 {
			p.Up = true
			p.Rx = values[0]
			p.Tx = values[1]
		}
		if i < len(before) {
			p = rates(p, before[i], delta)
		}
		out[i] = p
	}
	return out
}

// Poll exporters independently so an offline AP cannot delay a lease renewal.
func (g *Gateway) monitor(ctx context.Context, readings chan<- []physmetrics.Reading) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		data := g.collector.Collect(ctx)
		select {
		case readings <- data:
		case <-ctx.Done():
			return
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

func (g *Gateway) Run(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return errors.New("the gateway requires Linux")
	}
	if err := g.Clear(); err != nil {
		return err
	}
	return g.poll(ctx)
}

func (g *Gateway) poll(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	defer g.client.CloseIdleConnections()
	var id [12]byte
	rand.Read(id[:])
	management, err := g.management()
	if err != nil {
		return err
	}
	h := Hello{Session: hex.EncodeToString(id[:]), Enabled: g.cfg.Enabled, Management: management}
	updates := make(chan []physmetrics.Reading, 1)
	go g.monitor(ctx, updates)
	ticker := time.NewTicker(Heartbeat)
	defer ticker.Stop()
	var x *execution
	defer func() {
		if x != nil {
			x.cancel(context.Canceled)
			<-x.done
		}
	}()
	var prev time.Time
	var offline bool
	var failures uint32
	for ctx.Err() == nil {
		now := time.Now()
		h.Ports = g.inventory(h.Ports, now.Sub(prev))
		if management != nil {
			g.annotate(ctx, h.Ports)
		}
		prev = now
		select {
		case h.Readings = <-updates:
		default:
		}
		if x != nil {
			x.snapshot(&h)
			if h.Error == recoveryFailed {
				// Stop accepting work immediately. Retry locally even when there
				// is no controller to acknowledge the failure.
				<-x.done
				recovery := g.Clear()
				_, _ = g.sync(ctx, h)
				return errors.Join(errors.New(recoveryFailed), recovery)
			}
		}
		started := time.Now()
		d, err := g.sync(ctx, h)
		if err != nil {
			failures++
		} else {
			failures = 0
		}
		h.Control = &ControlTiming{Elapsed: uint32(time.Since(started).Milliseconds()), Failures: failures}
		if err != nil {
			if !offline && ctx.Err() == nil {
				log.Printf("gateway offline: %v", err)
			}
			offline = true
		} else {
			if offline {
				log.Print("gateway online")
				offline = false
			}
			if x != nil {
				if d.Ack == x.id {
					select {
					case <-x.done:
						x = nil
						h.Progress = Progress{}
						h.RunID = ""
						h.Confirmed = nil
					default:
						x.cancel(context.Canceled)
					}
				} else if d.LeaseID == x.id {
					select {
					case x.renew <- struct{}{}:
					default:
					}
				} else {
					x.cancel(context.Canceled)
				}
			} else if d.Configure != nil && d.Start == nil {
				g.install(ctx, management, *d.Configure, h.Ports)
			} else if g.cfg.Enabled && d.Start != nil && d.Start.ID == d.LeaseID {
				if err := allowedWork(*d.Start, management, h.Ports); err != nil {
					log.Print("gateway declined a command: ", err)
				} else {
					x = startExecution(ctx, g.engine, *d.Start, Lease)
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}
