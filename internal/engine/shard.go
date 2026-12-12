package engine

import (
	"context"
	"fmt"
	"math"
	"time"

	"tdalert/internal/metrics"
	"tdalert/internal/model"
)

const (
	maxBatch     = 256
	maxWindowLen = 100000 // hard cap on points kept per symbol for pct_move
)

type point struct {
	t time.Time
	p float64
}

type ruleState struct {
	rule  model.Rule
	init  bool
	armed bool
	fires uint64
}

type symState struct {
	lastTime time.Time
	lastSeq  uint64
	window   []point
	maxWin   time.Duration
	rules    map[string]*ruleState
}

type shard struct {
	in     chan model.Tick
	ctl    chan func(*shard)
	sink   Sink
	m      *metrics.Metrics
	syms   map[string]*symState
	onDone func(id string)
	now    func() time.Time
}

func newShard(queue int, sink Sink, m *metrics.Metrics, onDone func(string)) *shard {
	return &shard{
		in:     make(chan model.Tick, queue),
		ctl:    make(chan func(*shard), 64),
		sink:   sink,
		m:      m,
		syms:   make(map[string]*symState),
		onDone: onDone,
		now:    time.Now,
	}
}

func (s *shard) run(ctx context.Context) {
	batch := make([]model.Tick, 0, maxBatch)
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-s.ctl:
			f(s)
		case t := <-s.in:
			batch = append(batch[:0], t)
		drain:
			for len(batch) < maxBatch {
				select {
				case t2 := <-s.in:
					batch = append(batch, t2)
				default:
					break drain
				}
			}
			for i := range batch {
				s.process(batch[i])
			}
		}
	}
}

func (s *shard) sym(symbol string) *symState {
	st, ok := s.syms[symbol]
	if !ok {
		st = &symState{rules: make(map[string]*ruleState)}
		s.syms[symbol] = st
	}
	return st
}

func (s *shard) addRule(r model.Rule) {
	st := s.sym(r.Symbol)
	st.rules[r.ID] = &ruleState{rule: r}
	st.recomputeWindow()
}

func (s *shard) removeRule(id, symbol string) {
	st, ok := s.syms[symbol]
	if !ok {
		return
	}
	delete(st.rules, id)
	st.recomputeWindow()
}

func (st *symState) recomputeWindow() {
	var w time.Duration
	for _, rs := range st.rules {
		if rs.rule.Condition == model.CondPctMove {
			d := time.Duration(rs.rule.WindowSec) * time.Second
			if d > w {
				w = d
			}
		}
	}
	st.maxWin = w
	if w == 0 {
		st.window = nil
	}
}

func (st *symState) push(t time.Time, p float64) {
	st.window = append(st.window, point{t, p})
	cut := t.Add(-st.maxWin)
	idx := 0
	for idx < len(st.window) && st.window[idx].t.Before(cut) {
		idx++
	}
	if len(st.window)-idx > maxWindowLen {
		idx = len(st.window) - maxWindowLen
	}
	if idx > 0 {
		st.window = append(st.window[:0], st.window[idx:]...)
	}
}

// refPrice returns the oldest price at or after since.
func (st *symState) refPrice(since time.Time) (float64, bool) {
	for _, pt := range st.window {
		if !pt.t.Before(since) {
			return pt.p, true
		}
	}
	return 0, false
}

// evaluate returns whether the condition holds, whether the rule may re-arm,
// and the observed value (price or percent move).
func evaluate(st *symState, r model.Rule, price float64, at time.Time) (cond, rearm bool, observed float64) {
	h := r.HysteresisPct / 100
	switch r.Condition {
	case model.CondAbove:
		return price >= r.Threshold, price < r.Threshold*(1-h), price
	case model.CondBelow:
		return price <= r.Threshold, price > r.Threshold*(1+h), price
	case model.CondPctMove:
		ref, ok := st.refPrice(at.Add(-time.Duration(r.WindowSec) * time.Second))
		if !ok || ref == 0 {
			return false, true, 0
		}
		move := (price - ref) / ref * 100
		abs := math.Abs(move)
		return abs >= r.Threshold, abs < r.Threshold*(1-h), move
	}
	return false, false, 0
}

func (s *shard) process(t model.Tick) {
	if t.Price <= 0 || math.IsNaN(t.Price) || math.IsInf(t.Price, 0) {
		s.m.TicksInvalid.Add(1)
		return
	}
	st, ok := s.syms[t.Symbol]
	if !ok {
		return // nobody watches this symbol
	}
	if t.Seq != 0 && t.Seq <= st.lastSeq {
		s.m.TicksDup.Add(1)
		return
	}
	if !st.lastTime.IsZero() && t.EventTime.Before(st.lastTime) {
		s.m.TicksStale.Add(1)
		return
	}
	if t.Seq != 0 {
		st.lastSeq = t.Seq
	}
	st.lastTime = t.EventTime
	if st.maxWin > 0 {
		st.push(t.EventTime, t.Price)
	}

	removed := false
	for id, rs := range st.rules {
		cond, rearm, observed := evaluate(st, rs.rule, t.Price, t.EventTime)
		fire := false
		switch {
		case !rs.init:
			rs.init = true
			if cond && rs.rule.Trigger == model.TriggerLevel {
				fire = true
			} else {
				rs.armed = !cond
			}
		case cond && rs.armed:
			fire = true
		case !rs.armed && rearm:
			rs.armed = true
		}
		if !fire {
			continue
		}
		rs.armed = false
		rs.fires++
		now := s.now()
		a := model.Alert{
			ID:        fmt.Sprintf("%s-%d", rs.rule.ID, rs.fires),
			RuleID:    rs.rule.ID,
			UserID:    rs.rule.UserID,
			Symbol:    t.Symbol,
			Condition: rs.rule.Condition,
			Threshold: rs.rule.Threshold,
			Price:     t.Price,
			Observed:  observed,
			TickTime:  t.EventTime,
			FiredAt:   now,
			LatencyMs: float64(now.Sub(t.ReceivedAt).Microseconds()) / 1000,
		}
		s.m.AlertsFired.Add(1)
		s.m.RecordLatency(a.LatencyMs)
		s.sink.Emit(a)
		if rs.rule.Once {
			delete(st.rules, id)
			removed = true
			if s.onDone != nil {
				s.onDone(id)
			}
		}
	}
	if removed {
		st.recomputeWindow()
	}
}
