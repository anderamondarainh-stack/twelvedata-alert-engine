package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"tdalert/internal/metrics"
	"tdalert/internal/model"
)

type captureSink struct {
	mu  sync.Mutex
	got []model.Alert
	ch  chan model.Alert
}

func (c *captureSink) Emit(a model.Alert) {
	c.mu.Lock()
	c.got = append(c.got, a)
	c.mu.Unlock()
	if c.ch != nil {
		c.ch <- a
	}
}

func (c *captureSink) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.got))
	for i, a := range c.got {
		out[i] = a.ID
	}
	return out
}

var t0 = time.Date(2026, 12, 12, 8, 12, 0, 0, time.UTC)

func tick(sym string, price float64, sec int) model.Tick {
	at := t0.Add(time.Duration(sec) * time.Second)
	return model.Tick{Symbol: sym, Price: price, EventTime: at, ReceivedAt: at}
}

func newTestShard(t *testing.T, rules ...model.Rule) (*shard, *captureSink, *[]string) {
	t.Helper()
	sink := &captureSink{}
	var done []string
	s := newShard(16, sink, metrics.New(), func(id string) { done = append(done, id) })
	for _, r := range rules {
		if err := r.Validate(); err != nil {
			t.Fatalf("validate: %v", err)
		}
		s.addRule(r)
	}
	return s, sink, &done
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAboveFiresOncePerCrossing(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r1", Symbol: "AAPL", Condition: model.CondAbove, Threshold: 200})
	for i, p := range []float64{199, 201, 202, 203, 199, 200.5, 205} {
		s.process(tick("AAPL", p, i))
	}
	if got, want := sink.ids(), []string{"r1-1", "r1-2"}; !equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestCrossDoesNotFireIfAlreadyTrue(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r1", Symbol: "AAPL", Condition: model.CondAbove, Threshold: 200})
	for i, p := range []float64{210, 211, 212} {
		s.process(tick("AAPL", p, i))
	}
	if n := len(sink.ids()); n != 0 {
		t.Fatalf("expected no alert, got %d", n)
	}
}

func TestLevelFiresImmediately(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r1", Symbol: "AAPL", Condition: model.CondAbove, Threshold: 200, Trigger: model.TriggerLevel})
	s.process(tick("AAPL", 210, 0))
	s.process(tick("AAPL", 211, 1))
	if got := sink.ids(); !equal(got, []string{"r1-1"}) {
		t.Fatalf("got %v", got)
	}
}

func TestHysteresisPreventsFlapping(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r1", Symbol: "X", Condition: model.CondAbove, Threshold: 100, HysteresisPct: 1})
	for i, p := range []float64{99, 100, 99.5, 100, 98.9, 100} {
		s.process(tick("X", p, i))
	}
	// 99.5 is inside the 1% band, so no re-arm; 98.9 re-arms.
	if got := sink.ids(); !equal(got, []string{"r1-1", "r1-2"}) {
		t.Fatalf("got %v", got)
	}
}

func TestStaleAndDuplicateTicksIgnored(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r1", Symbol: "X", Condition: model.CondAbove, Threshold: 100})
	s.process(tick("X", 99, 10))
	s.process(tick("X", 101, 5)) // older than last seen: stale
	if n := len(sink.ids()); n != 0 {
		t.Fatalf("stale tick fired an alert")
	}
	a := tick("X", 101, 11)
	a.Seq = 7
	s.process(a)
	b := tick("X", 99, 12)
	b.Seq = 7 // duplicate sequence
	s.process(b)
	c := tick("X", 102, 13)
	c.Seq = 8
	s.process(c)
	if got := sink.ids(); !equal(got, []string{"r1-1"}) {
		t.Fatalf("got %v", got)
	}
	if s.m.TicksStale.Load() != 1 || s.m.TicksDup.Load() != 1 {
		t.Fatalf("stale=%d dup=%d", s.m.TicksStale.Load(), s.m.TicksDup.Load())
	}
}

func TestPctMoveWindow(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "p", Symbol: "BTC/USD", Condition: model.CondPctMove, Threshold: 2, WindowSec: 60})
	s.process(tick("BTC/USD", 100, 0))
	s.process(tick("BTC/USD", 101, 10))
	s.process(tick("BTC/USD", 102.5, 20)) // +2.5% vs 100 within 60s
	s.process(tick("BTC/USD", 102.6, 30)) // still beyond: no second alert
	if got := sink.ids(); !equal(got, []string{"p-1"}) {
		t.Fatalf("got %v", got)
	}
	sink.mu.Lock()
	obs := sink.got[0].Observed
	sink.mu.Unlock()
	if obs < 2.49 || obs > 2.51 {
		t.Fatalf("observed move %v", obs)
	}
}

func TestPctMoveIgnoresOldHistory(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "p", Symbol: "X", Condition: model.CondPctMove, Threshold: 2, WindowSec: 10})
	s.process(tick("X", 100, 0))
	s.process(tick("X", 101.5, 30))
	s.process(tick("X", 102.5, 35)) // +0.99% vs 101.5 inside the 10s window
	if n := len(sink.ids()); n != 0 {
		t.Fatalf("fired on stale window: %v", sink.ids())
	}
}

func TestOnceRuleRemoved(t *testing.T) {
	s, sink, done := newTestShard(t, model.Rule{ID: "o", Symbol: "X", Condition: model.CondBelow, Threshold: 50, Once: true})
	for i, p := range []float64{51, 49, 51, 48} {
		s.process(tick("X", p, i))
	}
	if got := sink.ids(); !equal(got, []string{"o-1"}) {
		t.Fatalf("got %v", got)
	}
	if !equal(*done, []string{"o"}) {
		t.Fatalf("onDone %v", *done)
	}
}

func TestInvalidPriceIgnored(t *testing.T) {
	s, sink, _ := newTestShard(t, model.Rule{ID: "r", Symbol: "X", Condition: model.CondBelow, Threshold: 10})
	s.process(tick("X", 11, 0))
	s.process(tick("X", 0, 1))
	s.process(tick("X", -5, 2))
	if n := len(sink.ids()); n != 0 {
		t.Fatalf("invalid price fired")
	}
}

func TestEngineEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &captureSink{ch: make(chan model.Alert, 16)}
	e := New(4, 1024, sink, metrics.New())
	e.Start(ctx)
	if _, err := e.AddRule(model.Rule{ID: "e", Symbol: "eth/usd", Condition: model.CondAbove, Threshold: 3000}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.AddRule(model.Rule{ID: "e", Symbol: "ETH/USD", Condition: model.CondAbove, Threshold: 1}); err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
	e.Ingest(tick("ETH/USD", 2990, 0))
	e.Ingest(tick("ETH/USD", 3001, 1))
	select {
	case a := <-sink.ch:
		if a.ID != "e-1" || a.Symbol != "ETH/USD" {
			t.Fatalf("unexpected alert %+v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no alert within 2s")
	}
	if !e.RemoveRule("e") || e.RemoveRule("e") {
		t.Fatal("RemoveRule semantics")
	}
}
