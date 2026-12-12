package stream

import (
	"math"
	"time"

	"tdalert/app/alert"
	"tdalert/app/httpx"
	"tdalert/app/market"
	"tdalert/app/rule"
)

// job is either a live tick or a function to run on the shard goroutine.
type job struct {
	tick     market.Tick
	received time.Time
	fn       func(*shard)
}

// binding is one rule on one symbol, with the state it keeps there.
type binding struct {
	rule  *rule.Rule
	state *rule.State
	// lastFire and repeats number the firings that share one tick timestamp,
	// so each gets its own alert ID.
	lastFire time.Time
	repeats  int
}

// baseCap bounds the 1-minute candles an eval symbol remembers.
const baseCap = 50_000

// symbolState is everything the engine knows about one symbol. It implements
// rule.Snapshot, so evaluating a rule allocates nothing.
type symbolState struct {
	price    float64
	hasPrice bool
	series   map[string]*market.Series // by interval name
	bindings []*binding
	// base is the 1-minute candle log of an eval symbol. Every stream
	// interval is a multiple of a minute, so a series a later rule asks for
	// can be rebuilt from it exactly, as if it had seen every tick.
	base    []market.Candle
	baseCur market.Candle
	baseOn  bool
}

func (st *symbolState) Price() (float64, bool) { return st.price, st.hasPrice }

func (st *symbolState) Indicator(spec market.IndicatorSpec) (float64, bool) {
	s, ok := st.series[spec.Interval]
	if !ok {
		return 0, false
	}
	return s.Value(spec)
}

func (st *symbolState) Field(string) (float64, bool) { return 0, false }

type shard struct {
	engine  *Engine
	jobs    chan job
	symbols map[string]*symbolState
}

func (s *shard) run() {
	defer s.engine.wg.Done()
	for j := range s.jobs {
		if j.fn != nil {
			j.fn(s)
			continue
		}
		s.process(j.tick, j.received)
	}
}

var minute, _ = market.StreamInterval("1min")

// process is the single path from a tick to an alert.
func (s *shard) process(t market.Tick, received time.Time) {
	e := s.engine
	st := s.symbols[t.Symbol]
	if st == nil {
		if !market.IsEval(t.Symbol) {
			e.Dropped.Add(1)
			return
		}
		// Eval symbols keep building candles even before a rule exists.
		st = &symbolState{}
		s.symbols[t.Symbol] = st
	}
	e.Ticks.Add(1)

	if market.IsEval(t.Symbol) {
		st.trackBase(t)
	}
	for _, series := range st.series {
		series.Tick(t.Price, t.TS)
	}
	st.price, st.hasPrice = t.Price, true

	for _, b := range st.bindings {
		fired, changed := b.rule.Evaluate(st, b.state)
		if !changed {
			continue
		}
		if !fired {
			e.sink.Clear(b.rule.ID, t.Symbol)
			continue
		}
		if t.TS.Equal(b.lastFire) {
			b.repeats++
		} else {
			b.lastFire, b.repeats = t.TS, 0
		}
		e.sink.Fire(alert.Alert{
			ID:          alert.NewID(b.rule.ID, t.Symbol, t.TS, b.repeats),
			RuleID:      b.rule.ID,
			UserID:      b.rule.UserID,
			Symbol:      t.Symbol,
			TriggeredAt: httpx.Time{Time: t.TS},
			DetectedAt:  httpx.Time{Time: detectedAt(t)},
			Values:      finite(b.rule.Values(st)),
		})
	}
	e.Latency.Observe(time.Since(received))
}

// detectedAt is now. For live ticks it is never before the tick's own time:
// a host clock that runs slightly behind the exchange must not make an alert
// look detected before it happened. Eval ticks carry arbitrary timestamps.
func detectedAt(t market.Tick) time.Time {
	now := time.Now()
	if !market.IsEval(t.Symbol) && t.TS.After(now) && t.TS.Sub(now) < time.Minute {
		return t.TS
	}
	return now
}

func finite(values map[string]float64) map[string]float64 {
	for k, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			delete(values, k)
		}
	}
	return values
}

func (st *symbolState) trackBase(t market.Tick) {
	b := minute.Bucket(t.TS)
	if st.baseOn && b.After(st.baseCur.Start) {
		if len(st.base) >= 2*baseCap {
			st.base = append(st.base[:0], st.base[len(st.base)-baseCap:]...)
		}
		st.base = append(st.base, st.baseCur)
		st.baseOn = false
	}
	if !st.baseOn {
		st.baseOn = true
		st.baseCur.Start = b
	}
	st.baseCur.Close = t.Price
}

func (s *shard) attach(r *rule.Rule, symbol string) {
	e := s.engine
	st := s.symbols[symbol]
	if st == nil {
		st = &symbolState{}
		s.symbols[symbol] = st
	}
	live := !market.IsEval(symbol)
	if len(st.bindings) == 0 && live && e.feed != nil {
		e.feed.Watch(symbol)
	}
	for _, spec := range r.Needs.Stream {
		iv, _ := market.StreamInterval(spec.Interval) // validated when the rule was created
		series := st.series[spec.Interval]
		if series == nil {
			series = market.NewSeries(iv)
			if st.series == nil {
				st.series = make(map[string]*market.Series)
			}
			st.series[spec.Interval] = series
			switch {
			case !live:
				for _, c := range st.base {
					series.Tick(c.Close, c.Start)
				}
				if st.baseOn {
					series.Tick(st.baseCur.Close, st.baseCur.Start)
				}
			case e.feed != nil:
				e.feed.Warm(symbol, iv)
			}
		}
		_ = series.Ensure(spec) // the spec was validated when the rule was created
	}
	state := r.NewState()
	if live && e.truth != nil {
		state.Truth = e.truth(r.ID, symbol)
	}
	st.bindings = append(st.bindings, &binding{rule: r, state: state})
}

func (s *shard) detach(r *rule.Rule, symbol string) {
	st := s.symbols[symbol]
	if st == nil {
		return
	}
	for i, b := range st.bindings {
		if b.rule.ID == r.ID {
			st.bindings = append(st.bindings[:i], st.bindings[i+1:]...)
			break
		}
	}
	if len(st.bindings) > 0 || market.IsEval(symbol) {
		return
	}
	// A live symbol without rules costs nothing: no state, no subscription.
	delete(s.symbols, symbol)
	if s.engine.feed != nil {
		s.engine.feed.Unwatch(symbol)
	}
}

func (s *shard) seed(symbol string, iv market.Interval, candles []market.Candle) {
	st := s.symbols[symbol]
	if st == nil {
		return
	}
	if series := st.series[iv.Name]; series != nil {
		series.Seed(candles, time.Now())
	}
}
