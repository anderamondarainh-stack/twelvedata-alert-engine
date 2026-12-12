// Package metrics keeps lock-free counters and a latency ring for p50/p99.
package metrics

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const latencyRing = 8192

// Metrics must be used through a pointer (it contains a mutex).
type Metrics struct {
	TicksIn         atomic.Uint64
	TicksStale      atomic.Uint64
	TicksDup        atomic.Uint64
	TicksInvalid    atomic.Uint64
	AlertsFired     atomic.Uint64
	AlertsDelivered atomic.Uint64
	AlertsDeduped   atomic.Uint64
	DeliveryErrors  atomic.Uint64

	mu      sync.Mutex
	lat     []float64
	latPos  int
	latFull bool

	rateMu      sync.Mutex
	lastTicks   uint64
	ticksPerSec float64
	peakPerSec  float64
	start       time.Time
}

// New returns an empty Metrics.
func New() *Metrics {
	return &Metrics{lat: make([]float64, latencyRing), start: time.Now()}
}

// RecordLatency stores one tick->alert latency in milliseconds.
func (m *Metrics) RecordLatency(ms float64) {
	m.mu.Lock()
	m.lat[m.latPos] = ms
	m.latPos++
	if m.latPos == len(m.lat) {
		m.latPos = 0
		m.latFull = true
	}
	m.mu.Unlock()
}

// Run updates ticks/second once per second until ctx is done.
func (m *Metrics) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur := m.TicksIn.Load()
			m.rateMu.Lock()
			m.ticksPerSec = float64(cur - m.lastTicks)
			if m.ticksPerSec > m.peakPerSec {
				m.peakPerSec = m.ticksPerSec
			}
			m.lastTicks = cur
			m.rateMu.Unlock()
		}
	}
}

func (m *Metrics) percentiles() (p50, p95, p99, max float64, n int) {
	m.mu.Lock()
	n = m.latPos
	if m.latFull {
		n = len(m.lat)
	}
	cp := make([]float64, n)
	copy(cp, m.lat[:n])
	m.mu.Unlock()
	if n == 0 {
		return 0, 0, 0, 0, 0
	}
	sort.Float64s(cp)
	q := func(p float64) float64 { return cp[int(float64(n-1)*p)] }
	return q(0.50), q(0.95), q(0.99), cp[n-1], n
}

// Snapshot returns a JSON-friendly view of all metrics.
func (m *Metrics) Snapshot() map[string]any {
	p50, p95, p99, mx, n := m.percentiles()
	m.rateMu.Lock()
	tps, peak := m.ticksPerSec, m.peakPerSec
	m.rateMu.Unlock()
	return map[string]any{
		"uptime_s":         time.Since(m.start).Seconds(),
		"ticks_in":         m.TicksIn.Load(),
		"ticks_per_sec":    tps,
		"ticks_per_sec_pk": peak,
		"ticks_stale":      m.TicksStale.Load(),
		"ticks_dup":        m.TicksDup.Load(),
		"ticks_invalid":    m.TicksInvalid.Load(),
		"alerts_fired":     m.AlertsFired.Load(),
		"alerts_delivered": m.AlertsDelivered.Load(),
		"alerts_deduped":   m.AlertsDeduped.Load(),
		"delivery_errors":  m.DeliveryErrors.Load(),
		"latency_ms": map[string]any{
			"p50": p50, "p95": p95, "p99": p99, "max": mx, "samples": n,
		},
	}
}
