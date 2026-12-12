// Package lab is the engine's own adversary. It replays a synthetic market
// into a real engine while injecting the failures that break alert engines
// (kill -9, torn writes, client retries, out-of-order batches, concurrent
// requests, rules changing mid-stream) and audits every alert against an
// oracle.
//
// The oracle in this file is deliberately the opposite of the engine: it is
// slow, keeps every tick and every candle, recomputes indicators from the
// whole history with textbook formulas, and interprets the rule JSON directly.
// It shares no code with the rule compiler, the candle builder or the
// incremental indicators, so when both agree on every alert, the engine's
// optimisations (incremental state, sharding, replay after restart) are shown
// to change nothing.
package lab

import (
	"encoding/json"
	"math"
	"reflect"
	"time"
)

type oracleKey struct {
	rule, symbol string
	ts           int64
}

type oracleTick struct {
	price float64
	ts    time.Time
}

type oracleSeries struct {
	width  time.Duration
	open   bool
	start  time.Time
	last   float64
	closes []float64
	// memo remembers an indicator until the next candle closes: the value is
	// still recomputed from the full history, just not on every tick.
	memo map[uintptr]memoValue
}

type memoValue struct {
	closes int
	v      float64
	ok     bool
}

func (s *oracleSeries) tick(price float64, ts time.Time) {
	bucket := ts.UTC().Truncate(s.width)
	if s.open && bucket.After(s.start) {
		s.closes = append(s.closes, s.last)
		s.open = false
	}
	if !s.open {
		s.open, s.start = true, bucket
	}
	s.last = price
}

type oracleSymbol struct {
	ticks  []oracleTick
	series map[string]*oracleSeries
}

// seriesFor builds a series the first time a rule needs it by replaying
// every tick the symbol ever had: no shortcuts.
func (s *oracleSymbol) seriesFor(interval string) *oracleSeries {
	if sr, ok := s.series[interval]; ok {
		return sr
	}
	widths := map[string]time.Duration{"1min": time.Minute, "5min": 5 * time.Minute, "15min": 15 * time.Minute, "1h": time.Hour}
	sr := &oracleSeries{width: widths[interval]}
	for _, t := range s.ticks {
		sr.tick(t.price, t.ts)
	}
	s.series[interval] = sr
	return sr
}

type oraclePrev struct {
	l, r float64
	ok   bool
}

type oracleRule struct {
	id        string
	symbols   []string
	condition any
	truth     map[string]bool
	prev      map[string][]oraclePrev
}

type oracle struct {
	symbols  map[string]*oracleSymbol
	rules    map[string]*oracleRule
	expected map[oracleKey]int
}

func newOracle() *oracle {
	return &oracle{symbols: map[string]*oracleSymbol{}, rules: map[string]*oracleRule{}, expected: map[oracleKey]int{}}
}

func (o *oracle) symbol(name string) *oracleSymbol {
	s, ok := o.symbols[name]
	if !ok {
		s = &oracleSymbol{series: map[string]*oracleSeries{}}
		o.symbols[name] = s
	}
	return s
}

func (o *oracle) addRule(id string, body []byte) {
	var in struct {
		Symbols   []string `json:"symbols"`
		Condition any      `json:"condition"`
	}
	if json.Unmarshal(body, &in) != nil {
		return
	}
	o.rules[id] = &oracleRule{id: id, symbols: in.Symbols, condition: in.Condition,
		truth: map[string]bool{}, prev: map[string][]oraclePrev{}}
}

func (o *oracle) deleteRule(id string) { delete(o.rules, id) }

// tick applies one tick and records which rules must fire on it.
func (o *oracle) tick(symbol string, price float64, ts time.Time) {
	s := o.symbol(symbol)
	s.ticks = append(s.ticks, oracleTick{price, ts})
	for _, sr := range s.series {
		sr.tick(price, ts)
	}
	for _, r := range o.rules {
		for _, sym := range r.symbols {
			if sym != symbol {
				continue
			}
			leaf := 0
			now := o.eval(r, s, symbol, r.condition, price, &leaf)
			if now && !r.truth[symbol] {
				o.expected[oracleKey{r.id, symbol, ts.UnixNano()}]++
			}
			r.truth[symbol] = now
		}
	}
}

func (o *oracle) eval(r *oracleRule, s *oracleSymbol, symbol string, cond any, price float64, leaf *int) bool {
	node := cond.(map[string]any)
	if kids, ok := node["all"].([]any); ok {
		res := true
		for _, k := range kids {
			if !o.eval(r, s, symbol, k, price, leaf) {
				res = false
			}
		}
		return res
	}
	if kids, ok := node["any"].([]any); ok {
		res := false
		for _, k := range kids {
			if o.eval(r, s, symbol, k, price, leaf) {
				res = true
			}
		}
		return res
	}
	i := *leaf
	*leaf++
	for len(r.prev[symbol]) <= i {
		r.prev[symbol] = append(r.prev[symbol], oraclePrev{})
	}
	l, lok := operand(s, node["left"].(map[string]any), price)
	rt, rok := operand(s, node["right"].(map[string]any), price)
	prev := r.prev[symbol][i]
	r.prev[symbol][i] = oraclePrev{l, rt, lok && rok}
	if !lok || !rok {
		return false
	}
	switch node["op"] {
	case "gt":
		return l > rt
	case "gte":
		return l >= rt
	case "lt":
		return l < rt
	case "lte":
		return l <= rt
	case "crosses_above":
		return prev.ok && prev.l <= prev.r && l > rt
	case "crosses_below":
		return prev.ok && prev.l >= prev.r && l < rt
	}
	return false
}

func operand(s *oracleSymbol, o map[string]any, price float64) (float64, bool) {
	if v, ok := o["value"].(float64); ok {
		return v, true
	}
	if _, ok := o["price"]; ok {
		return price, true
	}
	ind, ok := o["indicator"].(map[string]any)
	if !ok {
		return 0, false
	}
	sr := s.seriesFor(ind["interval"].(string))
	id := reflect.ValueOf(ind).Pointer()
	if m, ok := sr.memo[id]; ok && m.closes == len(sr.closes) {
		return m.v, m.ok
	}
	v, ok := indicatorValue(ind, sr.closes)
	if sr.memo == nil {
		sr.memo = map[uintptr]memoValue{}
	}
	sr.memo[id] = memoValue{len(sr.closes), v, ok}
	return v, ok
}

func indicatorValue(ind map[string]any, closes []float64) (float64, bool) {
	num := func(key string, def float64) int {
		if v, ok := ind[key].(float64); ok {
			return int(v)
		}
		return int(def)
	}
	output, _ := ind["output"].(string)
	switch ind["name"] {
	case "sma":
		return textbookSMA(closes, num("time_period", 9))
	case "ema":
		return last(textbookEMA(closes, num("time_period", 9)))
	case "rsi":
		return textbookRSI(closes, num("time_period", 14))
	case "roc":
		n := num("time_period", 9)
		if len(closes) <= n {
			return 0, false
		}
		return (closes[len(closes)-1]/closes[len(closes)-1-n] - 1) * 100, true
	case "macd":
		return textbookMACD(closes, num("fast_period", 12), num("slow_period", 26), num("signal_period", 9), output)
	case "bbands":
		n := num("time_period", 20)
		mean, ok := textbookSMA(closes, n)
		if !ok {
			return 0, false
		}
		var sq float64
		for _, c := range closes[len(closes)-n:] {
			sq += (c - mean) * (c - mean)
		}
		dev := 2 * math.Sqrt(sq/float64(n))
		if sd, ok := ind["sd"].(float64); ok {
			dev = sd * math.Sqrt(sq/float64(n))
		}
		switch output {
		case "middle_band":
			return mean, true
		case "lower_band":
			return mean - dev, true
		}
		return mean + dev, true
	}
	return 0, false
}

func last(xs []float64) (float64, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	return xs[len(xs)-1], true
}

func mean(xs []float64) float64 {
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func textbookSMA(closes []float64, n int) (float64, bool) {
	if len(closes) < n {
		return 0, false
	}
	return mean(closes[len(closes)-n:]), true
}

// textbookEMA returns the EMA series: the first value is the SMA of the
// first n inputs and sits at input index n-1.
func textbookEMA(xs []float64, n int) []float64 {
	if len(xs) < n {
		return nil
	}
	k := 2 / (float64(n) + 1)
	out := []float64{mean(xs[:n])}
	for _, x := range xs[n:] {
		prev := out[len(out)-1]
		out = append(out, prev+k*(x-prev))
	}
	return out
}

func textbookRSI(closes []float64, n int) (float64, bool) {
	if len(closes) <= n {
		return 0, false
	}
	var gain, loss float64
	for i := 1; i <= n; i++ {
		if d := closes[i] - closes[i-1]; d > 0 {
			gain += d
		} else {
			loss -= d
		}
	}
	gain, loss = gain/float64(n), loss/float64(n)
	for i := n + 1; i < len(closes); i++ {
		g, l := 0.0, 0.0
		if d := closes[i] - closes[i-1]; d > 0 {
			g = d
		} else {
			l = -d
		}
		gain = (gain*float64(n-1) + g) / float64(n)
		loss = (loss*float64(n-1) + l) / float64(n)
	}
	if gain+loss == 0 {
		return 0, true
	}
	return 100 * gain / (gain + loss), true
}

// textbookMACD follows TA-Lib: both EMAs start on candle slow-1, the fast
// one seeded with the SMA of the `fast` closes that end there.
func textbookMACD(closes []float64, fast, slow, signal int, output string) (float64, bool) {
	if len(closes) < slow {
		return 0, false
	}
	slowEMA := textbookEMA(closes, slow)
	fastEMA := textbookEMA(closes[slow-fast:], fast)
	line := make([]float64, len(slowEMA))
	for i := range slowEMA {
		line[i] = fastEMA[i] - slowEMA[i]
	}
	sig := textbookEMA(line, signal)
	if len(sig) == 0 {
		return 0, false
	}
	m, s := line[len(line)-1], sig[len(sig)-1]
	switch output {
	case "macd_signal":
		return s, true
	case "macd_hist":
		return m - s, true
	}
	return m, true
}
