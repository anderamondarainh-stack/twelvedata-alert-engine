// Package metrics has the one metric primitive the engine needs: a lock-free
// latency histogram cheap enough to update on every tick.
package metrics

import (
	"math"
	"math/bits"
	"sync/atomic"
	"time"
)

// Histogram counts durations in buckets whose width grows with the value:
// 4 buckets per power of two of microseconds, so any quantile is within ~19%.
type Histogram struct {
	buckets [160]atomic.Uint64
	count   atomic.Uint64
	max     atomic.Int64
}

func bucketOf(us uint64) int {
	if us < 4 {
		return int(us)
	}
	exp := bits.Len64(us) - 1               // floor(log2)
	sub := int((us >> (uint(exp) - 2)) & 3) // next two bits
	return min((exp-1)*4+sub, 159)
}

func lowerBound(b int) float64 {
	if b < 4 {
		return float64(b)
	}
	exp, sub := b/4+1, b%4
	return math.Ldexp(1+float64(sub)/4, exp)
}

// Observe records one duration.
func (h *Histogram) Observe(d time.Duration) {
	if d < 0 {
		d = 0
	}
	h.buckets[bucketOf(uint64(d/time.Microsecond))].Add(1)
	h.count.Add(1)
	for {
		cur := h.max.Load()
		if int64(d) <= cur || h.max.CompareAndSwap(cur, int64(d)) {
			return
		}
	}
}

// Count is the number of observations.
func (h *Histogram) Count() uint64 { return h.count.Load() }

// Max is the largest observation.
func (h *Histogram) Max() time.Duration { return time.Duration(h.max.Load()) }

// Quantile returns an upper estimate of the q-quantile (0 < q <= 1).
func (h *Histogram) Quantile(q float64) time.Duration {
	total := h.count.Load()
	if total == 0 {
		return 0
	}
	target := uint64(math.Ceil(q * float64(total)))
	var seen uint64
	for b := range h.buckets {
		seen += h.buckets[b].Load()
		if seen >= target {
			upper := time.Duration(lowerBound(b+1) * float64(time.Microsecond))
			return min(upper, h.Max())
		}
	}
	return h.Max()
}

// Reset forgets every observation.
func (h *Histogram) Reset() {
	for b := range h.buckets {
		h.buckets[b].Store(0)
	}
	h.count.Store(0)
	h.max.Store(0)
}
