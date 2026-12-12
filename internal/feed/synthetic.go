package feed

import (
	"context"
	"errors"
	"math/rand"
	"time"

	"tdalert/internal/model"
)

// Synthetic generates a random-walk feed at Rate ticks/second in total.
// Use it to rehearse the "we push far more data than you'd like" moment.
type Synthetic struct {
	Symbols []string
	Rate    int
	Vol     float64 // per-tick relative volatility, e.g. 0.0005
}

// Run emits ticks until ctx is cancelled.
func (s Synthetic) Run(ctx context.Context, ingest IngestFunc) error {
	if len(s.Symbols) == 0 {
		return errors.New("synthetic feed: no symbols")
	}
	vol := s.Vol
	if vol <= 0 {
		vol = 0.0005
	}
	const step = 10 * time.Millisecond
	perStep := s.Rate / 100
	if perStep < 1 {
		perStep = 1
	}
	prices := make([]float64, len(s.Symbols))
	seq := make([]uint64, len(s.Symbols))
	for i := range prices {
		prices[i] = 100
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	tk := time.NewTicker(step)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tk.C:
		}
		now := time.Now()
		for i := 0; i < perStep; i++ {
			j := rng.Intn(len(s.Symbols))
			prices[j] *= 1 + rng.NormFloat64()*vol
			seq[j]++
			ingest(model.Tick{Symbol: s.Symbols[j], Price: prices[j], Seq: seq[j], EventTime: now, ReceivedAt: now})
		}
	}
}
