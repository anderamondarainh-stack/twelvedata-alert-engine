package market

import "time"

// historyCap bounds the closes a series remembers so an indicator requested
// later can be bootstrapped without spending API credits.
const historyCap = 600

// MaxPeriod is the longest indicator period accepted on the stream: a series
// must be able to hold, and be warmed up with, enough candles to compute it.
const MaxPeriod = 400

// Series turns the ticks of one symbol and interval into candles and keeps
// the indicators that depend on them up to date. A candle closes when the
// first tick of a later interval arrives; indicators only ever see closed
// candles.
type Series struct {
	iv         Interval
	open       bool
	cur        Candle
	history    []float64 // closes of closed candles, oldest first, capped
	indicators map[string]*tracked
}

type tracked struct {
	spec IndicatorSpec
	ind  Indicator
}

// NewSeries creates an empty series.
func NewSeries(iv Interval) *Series {
	return &Series{iv: iv, indicators: make(map[string]*tracked)}
}

// Tick applies one tick. Ticks must arrive in time order.
func (s *Series) Tick(price float64, ts time.Time) {
	b := s.iv.Bucket(ts)
	if s.open && b.After(s.cur.Start) {
		s.closeCandle(s.cur.Close)
		s.open = false
	}
	if !s.open {
		s.open = true
		s.cur.Start = b
	}
	s.cur.Close = price
}

func (s *Series) closeCandle(c float64) {
	if len(s.history) >= 2*historyCap {
		s.history = append(s.history[:0], s.history[len(s.history)-historyCap:]...)
	}
	s.history = append(s.history, c)
	for _, t := range s.indicators {
		t.ind.Push(c)
	}
}

// Ensure makes sure the indicator for spec exists, bootstrapping it from the
// closes the series already knows.
func (s *Series) Ensure(spec IndicatorSpec) error {
	key := spec.Key()
	if _, ok := s.indicators[key]; ok {
		return nil
	}
	ind, err := NewIndicator(spec)
	if err != nil {
		return err
	}
	for _, c := range s.history {
		ind.Push(c)
	}
	s.indicators[key] = &tracked{spec: spec, ind: ind}
	return nil
}

// Value reads an indicator line as of the last closed candle.
func (s *Series) Value(spec IndicatorSpec) (float64, bool) {
	t, ok := s.indicators[spec.Key()]
	if !ok {
		return 0, false
	}
	return t.ind.Value(spec.Output)
}

// Seed replaces the history with warm-up candles from /time_series and
// rebuilds every indicator. Candles must be oldest first. Candles that are
// not older than the candle currently being built from ticks are ignored, so
// live data always wins over the (possibly partial) REST candle.
func (s *Series) Seed(candles []Candle, now time.Time) {
	limit := s.iv.Bucket(now)
	if s.open {
		limit = s.cur.Start
	}
	closes := make([]float64, 0, len(candles))
	for _, c := range candles {
		if c.Start.Before(limit) {
			closes = append(closes, c.Close)
		}
	}
	if len(closes) > historyCap {
		closes = closes[len(closes)-historyCap:]
	}
	s.history = closes
	for _, t := range s.indicators {
		t.ind, _ = NewIndicator(t.spec) // the spec built an indicator before
		for _, c := range closes {
			t.ind.Push(c)
		}
	}
}

// Closed reports how many closed candles the series remembers.
func (s *Series) Closed() int { return len(s.history) }
