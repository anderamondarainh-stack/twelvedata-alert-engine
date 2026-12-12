package daily

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"tdalert/app/alert"
	"tdalert/app/httpx"
	"tdalert/app/rule"
)

// KindState is the journal record of a daily rule's progress on one symbol.
const KindState = "daily"

// Progress is how far a daily rule has been evaluated on one symbol.
type Progress struct {
	RuleID   string     `json:"rule_id"`
	Symbol   string     `json:"symbol"`
	LastDate string     `json:"last_date"` // last candle already evaluated
	State    rule.State `json:"state"`
}

// Sink receives daily firings. alert.Service is the real one.
type Sink interface {
	FireOnce(a alert.Alert) bool
}

// Appender is the part of the journal this package needs.
type Appender interface {
	Append(kind string, v any) error
}

// Worker fires daily rules: on every pass it evaluates, for each rule and
// symbol, the daily candles that closed since the last one it saw. It
// implements rule.Listener.
type Worker struct {
	svc      *Service
	sink     Sink
	journal  Appender
	interval time.Duration

	mu       sync.Mutex
	rules    map[string]*rule.Rule
	progress map[string]*Progress // by rule ID + symbol
	wake     chan struct{}

	Passes atomic.Int64
}

// NewWorker creates the worker.
func NewWorker(svc *Service, sink Sink, interval time.Duration) *Worker {
	return &Worker{svc: svc, sink: sink, interval: interval,
		rules: make(map[string]*rule.Rule), progress: make(map[string]*Progress), wake: make(chan struct{}, 1)}
}

// SetJournal attaches the journal once it is open.
func (w *Worker) SetJournal(j Appender) { w.journal = j }

func key(ruleID, symbol string) string { return ruleID + "\x00" + symbol }

// Restore loads progress read from the journal.
func (w *Worker) Restore(p Progress) {
	w.mu.Lock()
	w.progress[key(p.RuleID, p.Symbol)] = &p
	w.mu.Unlock()
}

// RuleAdded implements rule.Listener.
func (w *Worker) RuleAdded(r *rule.Rule) {
	if r.Kind != rule.Daily {
		return
	}
	w.mu.Lock()
	w.rules[r.ID] = r
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}: // evaluate the new rule now, not at the next pass
	default:
	}
}

// RuleRemoved implements rule.Listener.
func (w *Worker) RuleRemoved(r *rule.Rule) {
	if r.Kind != rule.Daily {
		return
	}
	w.mu.Lock()
	delete(w.rules, r.ID)
	for _, sym := range r.Symbols {
		delete(w.progress, key(r.ID, sym))
	}
	w.mu.Unlock()
}

// Run evaluates until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		w.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.wake:
		}
	}
}

type task struct {
	rule   *rule.Rule
	symbol string
}

func (w *Worker) pass(ctx context.Context) {
	w.mu.Lock()
	var tasks []task
	for _, r := range w.rules {
		for _, sym := range r.Symbols {
			tasks = append(tasks, task{r, sym})
		}
	}
	w.mu.Unlock()
	if len(tasks) == 0 {
		return
	}
	queue := make(chan task)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range queue {
				if ctx.Err() == nil {
					w.evaluate(ctx, t)
				}
			}
		}()
	}
	for _, t := range tasks {
		queue <- t
	}
	close(queue)
	wg.Wait()
	w.Passes.Add(1)
}

// evaluate brings one rule up to date on one symbol.
func (w *Worker) evaluate(ctx context.Context, t task) {
	ds, err := w.svc.load(ctx, t.rule, t.symbol)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("daily rule not evaluated", "rule_id", t.rule.ID, "symbol", t.symbol, "err", err)
		}
		return
	}
	n := len(ds.candles)
	if n == 0 {
		return
	}
	k := key(t.rule.ID, t.symbol)
	w.mu.Lock()
	p := w.progress[k]
	w.mu.Unlock()

	var st *rule.State
	from := n - 1
	if p != nil {
		if p.LastDate >= ds.candles[n-1].Date {
			return // nothing closed since the last pass
		}
		st = t.rule.Fit(&p.State)
		for from > 0 && ds.candles[from-1].Date > p.LastDate {
			from--
		}
	} else {
		// A new rule is judged on the latest closed candle. The candle
		// before it only tells where both sides of a crossing were; like a
		// stream rule on its first tick, a condition that is already true
		// fires once.
		st = t.rule.NewState()
		if n >= 2 {
			before := *ds
			before.candles = ds.candles[:n-1]
			walk(t.rule, t.symbol, &before, st, n-2, n)
			st.Truth = false
		}
	}

	for _, f := range walk(t.rule, t.symbol, ds, st, from, from) {
		day, err := time.Parse(time.DateOnly, f.Date)
		if err != nil {
			continue
		}
		w.sink.FireOnce(alert.Alert{
			ID:          alert.NewDailyID(t.rule.ID, t.symbol, day),
			RuleID:      t.rule.ID,
			UserID:      t.rule.UserID,
			Symbol:      t.symbol,
			TriggeredAt: httpx.Time{Time: day},
			DetectedAt:  httpx.Time{Time: time.Now()},
			Values:      f.Values,
		})
	}

	next := &Progress{RuleID: t.rule.ID, Symbol: t.symbol, LastDate: ds.candles[n-1].Date, State: *st}
	if w.journal != nil {
		if err := w.journal.Append(KindState, next); err != nil {
			slog.Error("daily progress not persisted", "rule_id", t.rule.ID, "err", err)
		}
	}
	w.mu.Lock()
	if _, still := w.rules[t.rule.ID]; still {
		w.progress[k] = next
	}
	w.mu.Unlock()
}
