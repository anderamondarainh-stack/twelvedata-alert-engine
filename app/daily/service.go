package daily

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"tdalert/app/market"
	"tdalert/app/rule"
	"tdalert/app/twelvedata"
)

// Firing is one day on which a rule fired for a symbol.
type Firing struct {
	Symbol string             `json:"symbol"`
	Date   string             `json:"triggered_at"`
	Values map[string]float64 `json:"values"`
}

// dataset is everything one rule reads for one symbol.
type dataset struct {
	candles    []Candle
	indicators map[string]map[string]twelvedata.Point // spec key -> date -> lines
	fields     map[string]fieldValue
}

type fieldValue struct {
	v  float64
	ok bool
}

// day is a dataset seen on one date. It implements rule.Snapshot: price is
// the close of that day's candle, fields are the current values.
type day struct {
	data *dataset
	i    int
}

func (d *day) Price() (float64, bool) { return d.data.candles[d.i].Close, true }

func (d *day) Indicator(spec market.IndicatorSpec) (float64, bool) {
	p, ok := d.data.indicators[spec.Key()][d.data.candles[d.i].Date]
	if !ok {
		return 0, false
	}
	line := spec.Output
	if line == "" {
		line = p.First
	}
	v, ok := p.Lines[line]
	return v, ok
}

func (d *day) Field(path string) (float64, bool) {
	f := d.data.fields[path]
	return f.v, f.ok
}

// Service evaluates rules over daily data.
type Service struct {
	data *Data
}

// NewService creates the service.
func NewService(data *Data) *Service { return &Service{data: data} }

// load gathers the rule's data for a symbol. Everything is cached, so rules
// that share a symbol, an indicator or a fundamentals endpoint share credits.
func (s *Service) load(ctx context.Context, r *rule.Rule, symbol string) (*dataset, error) {
	entry, err := s.data.seriesFor(ctx, symbol)
	if err != nil {
		return nil, err
	}
	ds := &dataset{
		candles:    entry.candles.list,
		indicators: make(map[string]map[string]twelvedata.Point, len(r.Needs.Daily)),
		fields:     make(map[string]fieldValue, len(r.Needs.Fields)),
	}
	for _, spec := range r.Needs.Daily {
		if ds.indicators[spec.Key()], err = s.data.indicatorFor(ctx, symbol, spec, entry.meta); err != nil {
			return nil, fmt.Errorf("indicator %s: %w", spec.Label(), err)
		}
	}
	for _, path := range r.Needs.Fields {
		endpoint, rest, _ := strings.Cut(path, ".")
		doc, err := s.data.documentFor(ctx, endpoint, symbol)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", path, err)
		}
		v, ok := twelvedata.Lookup(doc, strings.Split(rest, "."))
		ds.fields[path] = fieldValue{v, ok}
	}
	return ds, nil
}

// walk evaluates the candles from index `from` on, updating st. Days before
// `emitFrom` only set the starting state (was the condition already true?
// where were both sides of a crossing?) and never fire.
func walk(r *rule.Rule, symbol string, ds *dataset, st *rule.State, from, emitFrom int) []Firing {
	var out []Firing
	view := &day{data: ds}
	for i := max(from, 0); i < len(ds.candles); i++ {
		view.i = i
		fired, _ := r.Evaluate(view, st)
		if fired && i >= emitFrom {
			out = append(out, Firing{Symbol: symbol, Date: ds.candles[i].Date, Values: finite(r.Values(view))})
		}
	}
	return out
}

// finite drops values JSON cannot carry (a fundamentals field can be "NaN").
func finite(values map[string]float64) map[string]float64 {
	for k, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			delete(values, k)
		}
	}
	return values
}

// Backtest returns what the rule would have fired over the last `days`
// closed daily candles of each of its symbols. The candle before the window
// sets the starting state, so a condition that was already true when the
// window opens does not count as "becoming true" on its first day.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) ([]Firing, error) {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firings  = []Firing{}
		firstErr error
		slots    = make(chan struct{}, 8)
	)
	for _, symbol := range r.Symbols {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			ds, err := s.load(ctx, r, symbol)
			var got []Firing
			if err == nil {
				start := max(len(ds.candles)-days, 0)
				got = walk(r, symbol, ds, r.NewState(), start-1, start)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("symbol %s: %w", symbol, err)
			}
			firings = append(firings, got...)
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	sort.Slice(firings, func(i, j int) bool {
		if firings[i].Date != firings[j].Date {
			return firings[i].Date < firings[j].Date
		}
		return firings[i].Symbol < firings[j].Symbol
	})
	return firings, nil
}
