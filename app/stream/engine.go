// Package stream evaluates stream rules on ticks. Ticks come from the Twelve
// Data WebSocket (worker.go) or from POST /eval/ticks (controller.go); both
// end in Engine.process, so there is exactly one code path from a tick to an
// alert.
package stream

import (
	"hash/maphash"
	"sync"
	"sync/atomic"
	"time"

	"tdalert/app/alert"
	"tdalert/app/market"
	"tdalert/app/metrics"
	"tdalert/app/rule"
)

// Sink receives what the engine decides. alert.Service is the real one.
type Sink interface {
	Fire(a alert.Alert)
	Clear(ruleID, symbol string)
}

// Feed is told which live symbols have rules, so only those are subscribed
// and warmed up. Eval symbols never reach it.
type Feed interface {
	// Watch is called when a symbol gets its first rule.
	Watch(symbol string)
	// Unwatch is called when a symbol loses its last rule.
	Unwatch(symbol string)
	// Warm asks for /time_series history of a new series. The feed answers
	// later with Engine.Seed.
	Warm(symbol string, iv market.Interval)
}

// Engine shards symbols over goroutines. A symbol always lands on the same
// shard, and a shard is the only goroutine that touches its symbols, so tick
// order per symbol is preserved and evaluation takes no locks.
type Engine struct {
	shards []*shard
	seed   maphash.Seed
	sink   Sink
	feed   Feed
	// truth answers, while rules are restored after a restart, whether a
	// rule had already fired on a live symbol.
	truth func(ruleID, symbol string) bool

	Ticks   atomic.Uint64
	Dropped atomic.Uint64 // live ticks for symbols without rules
	Latency metrics.Histogram
	wg      sync.WaitGroup

	// closing guards the shard queues against sends after Close: the feed's
	// goroutines may still deliver a tick while the engine shuts down.
	closing sync.RWMutex
	closed  bool
}

// send queues a job unless the engine is closed.
func (e *Engine) send(s *shard, j job) bool {
	e.closing.RLock()
	defer e.closing.RUnlock()
	if e.closed {
		return false
	}
	s.jobs <- j
	return true
}

// Options configures an Engine.
type Options struct {
	Shards int
	Queue  int
	Sink   Sink
	Feed   Feed
	Truth  func(ruleID, symbol string) bool
}

// NewEngine starts the shards.
func NewEngine(o Options) *Engine {
	if o.Shards < 1 {
		o.Shards = 1
	}
	if o.Queue < 1 {
		o.Queue = 4096
	}
	e := &Engine{seed: maphash.MakeSeed(), sink: o.Sink, feed: o.Feed, truth: o.Truth}
	for i := 0; i < o.Shards; i++ {
		s := &shard{engine: e, jobs: make(chan job, o.Queue), symbols: make(map[string]*symbolState)}
		e.shards = append(e.shards, s)
		e.wg.Add(1)
		go s.run()
	}
	return e
}

func (e *Engine) shardFor(symbol string) *shard {
	return e.shards[maphash.String(e.seed, symbol)%uint64(len(e.shards))]
}

// Ingest queues one live tick. It blocks when the shard is saturated: slowing
// the reader is better than dropping the tick that crosses a threshold.
func (e *Engine) Ingest(t market.Tick) {
	e.send(e.shardFor(t.Symbol), job{tick: t, received: time.Now()})
}

// IngestBatch applies ticks and returns once every one of them has been
// checked against the rules and its alerts handed to the sink. Order per
// symbol is the order in the slice.
func (e *Engine) IngestBatch(ticks []market.Tick) {
	now := time.Now()
	var wg sync.WaitGroup
	if len(e.shards) == 1 {
		wg.Add(1)
		if e.send(e.shards[0], job{fn: func(s *shard) {
			for _, t := range ticks {
				s.process(t, now)
			}
			wg.Done()
		}}) {
			wg.Wait()
		}
		return
	}
	per := make(map[*shard][]market.Tick)
	for _, t := range ticks {
		s := e.shardFor(t.Symbol)
		per[s] = append(per[s], t)
	}
	wg.Add(len(per))
	for s, batch := range per {
		if !e.send(s, job{fn: func(s *shard) {
			for _, t := range batch {
				s.process(t, now)
			}
			wg.Done()
		}}) {
			wg.Done()
		}
	}
	wg.Wait()
}

// RuleAdded implements rule.Listener: stream rules are attached to each of
// their symbols. It returns when every shard has the rule.
func (e *Engine) RuleAdded(r *rule.Rule) {
	if r.Kind != rule.Stream {
		return
	}
	var wg sync.WaitGroup
	wg.Add(len(r.Symbols))
	for _, sym := range r.Symbols {
		if !e.send(e.shardFor(sym), job{fn: func(s *shard) { s.attach(r, sym); wg.Done() }}) {
			wg.Done()
		}
	}
	wg.Wait()
}

// RuleRemoved implements rule.Listener.
func (e *Engine) RuleRemoved(r *rule.Rule) {
	if r.Kind != rule.Stream {
		return
	}
	var wg sync.WaitGroup
	wg.Add(len(r.Symbols))
	for _, sym := range r.Symbols {
		if !e.send(e.shardFor(sym), job{fn: func(s *shard) { s.detach(r, sym); wg.Done() }}) {
			wg.Done()
		}
	}
	wg.Wait()
}

// Seed delivers warm-up candles (oldest first) for a live series.
func (e *Engine) Seed(symbol string, iv market.Interval, candles []market.Candle) {
	e.send(e.shardFor(symbol), job{fn: func(s *shard) { s.seed(symbol, iv, candles) }})
}

// Stats is a point-in-time view of the engine's size.
type Stats struct {
	Symbols  int `json:"symbols"`
	Bindings int `json:"rule_symbol_pairs"`
	Series   int `json:"candle_series"`
	Queued   int `json:"queued_ticks"`
}

// Stats asks every shard for its size.
func (e *Engine) Stats() Stats {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var out Stats
	wg.Add(len(e.shards))
	for _, s := range e.shards {
		out.Queued += len(s.jobs)
		ok := e.send(s, job{fn: func(s *shard) {
			mu.Lock()
			for _, st := range s.symbols {
				out.Symbols++
				out.Bindings += len(st.bindings)
				out.Series += len(st.series)
			}
			mu.Unlock()
			wg.Done()
		}})
		if !ok {
			wg.Done()
		}
	}
	wg.Wait()
	return out
}

// Close stops the shards after they drain their queues.
func (e *Engine) Close() {
	e.closing.Lock()
	if e.closed {
		e.closing.Unlock()
		return
	}
	e.closed = true
	e.closing.Unlock()
	for _, s := range e.shards {
		close(s.jobs)
	}
	e.wg.Wait()
}
