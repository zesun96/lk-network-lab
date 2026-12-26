package qa

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Limits apply only to synthetic load. The portal and human calls remain live.
type Limits struct {
	MinAvailableMiB  int64 `json:"minAvailableMiB"`
	MaxPendingRows   int64 `json:"maxPendingRows"`
	MaxStorageErrors int64 `json:"maxStorageErrors"`
}

func defaultLimits() Limits {
	return Limits{MinAvailableMiB: 768, MaxPendingRows: 5000, MaxStorageErrors: 3}
}

func LoadLimits(get func(string) string) (Limits, error) {
	l := defaultLimits()
	for name, field := range map[string]*int64{
		"QA_MIN_AVAILABLE_MIB":  &l.MinAvailableMiB,
		"QA_MAX_PENDING_ROWS":   &l.MaxPendingRows,
		"QA_MAX_STORAGE_ERRORS": &l.MaxStorageErrors,
	} {
		if raw := get(name); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 32)
			if err != nil || v < 1 {
				return Limits{}, fmt.Errorf("%s must be a positive integer", name)
			}
			*field = v
		}
	}
	return l, nil
}

type pressure struct {
	Limits        Limits `json:"limits"`
	Samples       int    `json:"samples"`
	Failures      int    `json:"metricsFailures"`
	Resets        int    `json:"counterResets"`
	Rows          int64  `json:"rows"`
	Rejected      int64  `json:"rejected"`
	StorageErrors int64  `json:"storageErrors"`
	PeakPending   int64  `json:"peakPendingRows"`
	MinFree       int64  `json:"minFreeMiB,omitempty"`
	Reason        string `json:"stopReason,omitempty"`
}
type metrics struct{ rows, rejected, storage, pending int64 }

func readMetrics(ctx context.Context, client *http.Client, collector string) (metrics, bool) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, collector+"/metrics", nil)
	if err != nil {
		return metrics{}, false
	}
	res, err := client.Do(req)
	if err != nil {
		return metrics{}, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return metrics{}, false
	}
	var v metrics
	fields := map[string]*int64{
		"observer_rows_total":           &v.rows,
		"observer_rejected_total":       &v.rejected,
		"observer_storage_errors_total": &v.storage,
		"observer_pending_rows":         &v.pending,
	}
	s := bufio.NewScanner(io.LimitReader(res.Body, 64<<10))
	for s.Scan() {
		parts := strings.Fields(s.Text())
		if len(parts) != 2 {
			continue
		}
		if dest := fields[parts[0]]; dest != nil {
			value, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil || value < 0 {
				return metrics{}, false
			}
			*dest = value
			delete(fields, parts[0])
		}
	}
	return v, s.Err() == nil && len(fields) == 0
}

type budget struct {
	pressure
	last                  metrics
	missing, low, backlog int
}

func consecutive(n int, condition bool) int {
	if condition {
		return n + 1
	}
	return 0
}
func (b *budget) observe(freeKiB int64, v metrics, ok bool) {
	if b.Reason != "" {
		return
	}
	free := freeKiB / 1024
	if freeKiB > 0 && (b.MinFree == 0 || free < b.MinFree) {
		b.MinFree = free
	}
	b.low = consecutive(b.low, freeKiB > 0 && free < b.Limits.MinAvailableMiB)
	b.missing = consecutive(b.missing, !ok)
	b.backlog = consecutive(b.backlog, ok && v.pending >= b.Limits.MaxPendingRows)
	if !ok {
		b.Failures++
	} else {
		if b.Samples > 0 {
			prev := b.last
			if v.rows < prev.rows || v.storage < prev.storage || v.rejected < prev.rejected {
				b.Resets++
				prev = metrics{}
			}
			b.Rows += v.rows - prev.rows
			b.StorageErrors += v.storage - prev.storage
			b.Rejected += v.rejected - prev.rejected
		}
		b.last = v
		b.PeakPending = max(b.PeakPending, v.pending)
		b.Samples++
	}
	switch {
	case b.low >= 3:
		b.Reason = "QA host available memory below budget"
	case b.missing >= 3:
		b.Reason = "QA collector metrics unavailable"
	case b.backlog >= 3:
		b.Reason = "QA collector pending row limit reached"
	case b.StorageErrors >= b.Limits.MaxStorageErrors:
		b.Reason = "QA collector storage error limit reached"
	}
}

// Keep probing even if a generator has stopped emitting progress. Publish a new
// immutable snapshot for each tick. The stop signal cancels only the media run.
func (s *Server) watchPressure(ctx context.Context, stop context.CancelFunc, publish func(*pressure)) {
	b := budget{pressure: pressure{Limits: s.cfg.Limits}}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		v, ok := readMetrics(ctx, s.client, s.cfg.Collector)
		if ctx.Err() != nil {
			return
		}
		b.observe(numberField("/proc/meminfo", "MemAvailable:"), v, ok)
		snapshot := b.pressure
		publish(&snapshot)
		if b.Reason != "" {
			stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
