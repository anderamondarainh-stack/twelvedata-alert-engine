// Package engine evaluates rules against ticks.
//
// Design: symbols are hashed onto N shards. Each shard is a single goroutine
// that owns its symbol state and rules, so evaluation needs no locks and
// per-symbol order is preserved. Ingest blocks when a shard is full
// (backpressure) instead of silently dropping ticks: a dropped tick can be
// the one that crosses a threshold.
package engine

import (
	"context"
	"errors"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	"tdalert/internal/metrics"
	"tdalert/internal/model"
)

// Sink receives fired alerts (the notify.Dispatcher in production).
type Sink interface {
	Emit(a model.Alert)
}

// ErrDuplicate is returned when a rule ID already exists.
var ErrDuplicate = errors.New("rule id already exists")

// Engine routes ticks and rule changes to shards.
type Engine struct {
	shards []*shard
	m      *metrics.Metrics
	done   <-chan struct{} // closed when the engine's context ends

	mu    sync.RWMutex
	rules map[string]model.Rule
	used  map[string]struct{}
}

// New builds an engine with nShards shards of queue capacity each.
func New(nShards, queue int, sink Sink, m *metrics.Metrics) *Engine {
	if nShards < 1 {
		nShards = 1
	}
	if queue < 1 {
		queue = 1024
	}
	e := &Engine{m: m, rules: make(map[string]model.Rule), used: make(map[string]struct{})}
	for i := 0; i < nShards; i++ {
		e.shards = append(e.shards, newShard(queue, sink, m, e.forget))
	}
	return e
}

// Start launches one goroutine per shard.
func (e *Engine) Start(ctx context.Context) {
	e.done = ctx.Done()
	for _, s := range e.shards {
		go s.run(ctx)
	}
}

func (e *Engine) shardFor(symbol string) *shard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(symbol))
	return e.shards[h.Sum32()%uint32(len(e.shards))]
}

// NormSymbol canonicalises a ticker ("btc/usd " -> "BTC/USD").
func NormSymbol(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Ingest routes a tick to its shard. Blocks if the shard queue is full.
func (e *Engine) Ingest(t model.Tick) {
	t.Symbol = NormSymbol(t.Symbol)
	if t.ReceivedAt.IsZero() {
		t.ReceivedAt = time.Now()
	}
	if t.EventTime.IsZero() {
		t.EventTime = t.ReceivedAt
	}
	e.m.TicksIn.Add(1)
	select {
	case e.shardFor(t.Symbol).in <- t:
	case <-e.done:
	}
}

// AddRule validates and registers a rule.
func (e *Engine) AddRule(r model.Rule) (model.Rule, error) {
	r.Symbol = NormSymbol(r.Symbol)
	if err := r.Validate(); err != nil {
		return r, err
	}
	if r.ID == "" {
		r.ID = model.NewID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	e.mu.Lock()
	// IDs are never reused: alert IDs (ruleID-n) are dedup keys downstream,
	// so a recreated rule with an old ID would have its alerts suppressed.
	if _, ok := e.used[r.ID]; ok {
		e.mu.Unlock()
		return r, ErrDuplicate
	}
	e.used[r.ID] = struct{}{}
	e.rules[r.ID] = r
	e.mu.Unlock()

	rc := r
	e.exec(rc.Symbol, func(s *shard) { s.addRule(rc) })
	return r, nil
}

// exec runs f on the shard goroutine that owns symbol and waits for it, so a
// tick ingested after AddRule/RemoveRule returns always sees the change.
func (e *Engine) exec(symbol string, f func(*shard)) {
	finished := make(chan struct{})
	select {
	case e.shardFor(symbol).ctl <- func(s *shard) {
		f(s)
		close(finished)
	}:
	case <-e.done:
		return
	}
	select {
	case <-finished:
	case <-e.done:
	}
}

// RemoveRule deletes a rule; returns false if it did not exist.
func (e *Engine) RemoveRule(id string) bool {
	e.mu.Lock()
	r, ok := e.rules[id]
	if ok {
		delete(e.rules, id)
	}
	e.mu.Unlock()
	if !ok {
		return false
	}
	e.exec(r.Symbol, func(s *shard) { s.removeRule(r.ID, r.Symbol) })
	return true
}

// forget is called by a shard (from its own goroutine) when a Once rule fired.
func (e *Engine) forget(id string) {
	e.mu.Lock()
	delete(e.rules, id)
	e.mu.Unlock()
}

// Rules lists active rules, oldest first.
func (e *Engine) Rules() []model.Rule {
	e.mu.RLock()
	out := make([]model.Rule, 0, len(e.rules))
	for _, r := range e.rules {
		out = append(out, r)
	}
	e.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// QueueDepth returns the total number of ticks waiting in shard queues.
func (e *Engine) QueueDepth() int {
	n := 0
	for _, s := range e.shards {
		n += len(s.in)
	}
	return n
}
