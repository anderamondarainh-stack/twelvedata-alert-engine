package stream

import (
	"fmt"
	"testing"
	"time"

	"tdalert/app/alert"
	"tdalert/app/market"
	"tdalert/app/rule"
)

type countingSink struct{ fired, cleared int64 }

func (s *countingSink) Fire(alert.Alert)     { s.fired++ }
func (s *countingSink) Clear(string, string) { s.cleared++ }

func benchRule(b *testing.B, id int, symbol string, level float64) *rule.Rule {
	b.Helper()
	body := fmt.Sprintf(`{"symbols": [%q], "condition": {"all": [
		{"left": {"price": {}}, "op": "crosses_above", "right": {"value": %g}},
		{"left": {"indicator": {"name": "rsi", "interval": "1min", "time_period": 14}}, "op": "lt", "right": {"value": 70}}]}}`, symbol, level)
	r, err := rule.Parse([]byte(body))
	if err != nil {
		b.Fatal(err)
	}
	r.ID, r.UserID = fmt.Sprintf("r%d", id), fmt.Sprintf("u%d", id%500)
	return r
}

// The market of level 5: 2,000 symbols, 500 users, 20,000 rules. A tick
// only looks at the 10 rules of its own symbol, so cost per tick does not
// depend on how many rules or symbols exist in total.
func BenchmarkTick20kRulesOver2kSymbols(b *testing.B) {
	benchTicks(b, 2_000, 10)
}

// The worst case for one symbol: 1,000 rules all watching it.
func BenchmarkTick1kRulesOnOneSymbol(b *testing.B) {
	benchTicks(b, 1, 1_000)
}

func benchTicks(b *testing.B, symbols, rulesPerSymbol int) {
	sink := &countingSink{}
	e := NewEngine(Options{Shards: 1, Sink: sink})
	defer e.Close()
	names := make([]string, symbols)
	for s := range names {
		names[s] = fmt.Sprintf("SYM%d/USD", s)
		for r := 0; r < rulesPerSymbol; r++ {
			e.RuleAdded(benchRule(b, s*rulesPerSymbol+r, names[s], 100+float64(r%20)*0.1))
		}
	}
	ticks := make([]market.Tick, 4096)
	start := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for i := range ticks {
		ticks[i] = market.Tick{Symbol: names[i%symbols], Price: 100 + float64(i%37)*0.1}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for done := 0; done < b.N; {
		n := min(len(ticks), b.N-done)
		for i := 0; i < n; i++ {
			ticks[i].TS = start.Add(time.Duration(done+i) * 250 * time.Millisecond)
		}
		e.IngestBatch(ticks[:n])
		done += n
	}
	b.StopTimer()
	b.ReportMetric(float64(sink.fired)/float64(b.N), "alerts/tick")
}
