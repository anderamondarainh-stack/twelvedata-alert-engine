// Package market holds the pure market-data building blocks: ticks, candle
// intervals, the tick-to-candle builder and incremental indicators. Nothing in
// here does I/O, so the same code serves the live stream, eval ticks, replay
// after a restart and the tests.
package market

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// EvalPrefix marks symbols that only exist for POST /eval/ticks.
const EvalPrefix = "EVAL:"

// IsEval reports whether the symbol is an eval-only symbol.
func IsEval(symbol string) bool { return strings.HasPrefix(symbol, EvalPrefix) }

// Tick is one price observation. TS is the time of the tick at the source.
type Tick struct {
	Symbol string
	Price  float64
	TS     time.Time
}

// Candle is a closed (or seeding) candle; only the close feeds indicators
// because every stream indicator we support is close-based.
type Candle struct {
	Start time.Time
	Close float64
}

// Interval is a candle width. Daily is special: it is never built from ticks.
type Interval struct {
	Name string
	D    time.Duration
}

// Daily is the only interval served from REST daily candles.
const Daily = "1day"

var streamIntervals = map[string]time.Duration{
	"1min":  time.Minute,
	"5min":  5 * time.Minute,
	"15min": 15 * time.Minute,
	"30min": 30 * time.Minute,
	"45min": 45 * time.Minute,
	"1h":    time.Hour,
	"2h":    2 * time.Hour,
	"4h":    4 * time.Hour,
}

// StreamInterval resolves a stream interval name.
func StreamInterval(name string) (Interval, bool) {
	d, ok := streamIntervals[name]
	return Interval{Name: name, D: d}, ok
}

// SupportedIntervals lists every accepted interval, for 400 reasons.
func SupportedIntervals() string {
	names := make([]string, 0, len(streamIntervals))
	for n := range streamIntervals {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return streamIntervals[names[i]] < streamIntervals[names[j]] })
	return strings.Join(names, ", ") + " on the stream; " + Daily + " in daily rules"
}

// Bucket returns the start of the candle that contains ts.
func (iv Interval) Bucket(ts time.Time) time.Time { return ts.UTC().Truncate(iv.D) }

// IndicatorSpec identifies one indicator line on one interval. Two rules with
// the same spec share a single indicator instance.
type IndicatorSpec struct {
	Name     string
	Interval string
	Output   string
	// Params are the numeric parameters after defaults were applied, in the
	// order the indicator declares them.
	Params []ParamValue
	// Query is the canonical parameter string of a daily indicator, passed
	// to the API as is. Stream indicators leave it empty.
	Query string
	key   string
}

// Sealed returns the spec with its key precomputed, so reading the indicator
// on every tick does not build a string.
func (s IndicatorSpec) Sealed() IndicatorSpec {
	s.key = ""
	s.key = s.Key()
	return s
}

// ParamValue is one resolved indicator parameter.
type ParamValue struct {
	Name  string
	Value float64
}

// Key identifies the indicator instance (without the output line).
func (s IndicatorSpec) Key() string {
	if s.key != "" {
		return s.key
	}
	var b strings.Builder
	b.WriteString(s.Name)
	for _, p := range s.Params {
		fmt.Fprintf(&b, ",%s=%g", p.Name, p.Value)
	}
	if s.Query != "" {
		b.WriteString("?" + s.Query)
	}
	return b.String()
}

// Label is the human name used in alert values, e.g. "rsi(5min,time_period=14)".
func (s IndicatorSpec) Label() string {
	var b strings.Builder
	b.WriteString(s.Name)
	b.WriteString("(" + s.Interval)
	for _, p := range s.Params {
		fmt.Fprintf(&b, ",%s=%g", p.Name, p.Value)
	}
	if s.Query != "" {
		b.WriteString("," + strings.ReplaceAll(s.Query, "&", ","))
	}
	b.WriteString(")")
	if s.Output != "" && s.Output != s.Name {
		b.WriteString("." + s.Output)
	}
	return b.String()
}

// Param returns a resolved parameter by name.
func (s IndicatorSpec) Param(name string) float64 {
	for _, p := range s.Params {
		if p.Name == name {
			return p.Value
		}
	}
	return 0
}
