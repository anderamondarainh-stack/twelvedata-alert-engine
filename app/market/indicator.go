package market

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Indicator is an incremental, close-based indicator. Push feeds one closed
// candle; Value reads a line once enough candles were seen. Memory is O(period).
//
// Seeding follows the TA-Lib conventions the Twelve Data API uses, so values
// agree with the API on the same candles: EMA starts as the SMA of the first
// n closes, RSI uses Wilder smoothing, MACD aligns both EMAs on the slow
// period and seeds the signal with the SMA of the first MACD values.
type Indicator interface {
	Push(close float64)
	Value(output string) (float64, bool)
}

// ParamDef declares one numeric parameter of a stream indicator.
type ParamDef struct {
	Name    string
	Default float64
	Min     float64
}

// IndicatorDef is the single place a stream indicator is declared: its
// parameters, its output lines (first one is the default) and its constructor.
// Adding a stream indicator means adding one entry to streamIndicators.
type IndicatorDef struct {
	Params  []ParamDef
	Outputs []string
	New     func(p func(string) int, pf func(string) float64) Indicator
}

var streamIndicators = map[string]IndicatorDef{
	"sma": {
		Params:  []ParamDef{{"time_period", 9, 1}},
		Outputs: []string{"sma"},
		New:     func(p func(string) int, _ func(string) float64) Indicator { return newSMA(p("time_period")) },
	},
	"ema": {
		Params:  []ParamDef{{"time_period", 9, 1}},
		Outputs: []string{"ema"},
		New: func(p func(string) int, _ func(string) float64) Indicator {
			return &single{ema: newEMA(p("time_period"))}
		},
	},
	"rsi": {
		Params:  []ParamDef{{"time_period", 14, 1}},
		Outputs: []string{"rsi"},
		New:     func(p func(string) int, _ func(string) float64) Indicator { return &rsi{n: p("time_period")} },
	},
	"roc": {
		Params:  []ParamDef{{"time_period", 9, 1}},
		Outputs: []string{"roc"},
		New: func(p func(string) int, _ func(string) float64) Indicator {
			return &roc{win: newRing(p("time_period") + 1)}
		},
	},
	"macd": {
		Params:  []ParamDef{{"fast_period", 12, 1}, {"slow_period", 26, 2}, {"signal_period", 9, 1}},
		Outputs: []string{"macd", "macd_signal", "macd_hist"},
		New: func(p func(string) int, _ func(string) float64) Indicator {
			return newMACD(p("fast_period"), p("slow_period"), p("signal_period"))
		},
	},
	"bbands": {
		Params:  []ParamDef{{"time_period", 20, 1}, {"sd", 2, 0}},
		Outputs: []string{"upper_band", "middle_band", "lower_band"},
		New: func(p func(string) int, pf func(string) float64) Indicator {
			return &bbands{win: newRing(p("time_period")), sd: pf("sd")}
		},
	},
}

// StreamIndicatorDef returns the declaration of a stream indicator.
func StreamIndicatorDef(name string) (IndicatorDef, bool) {
	d, ok := streamIndicators[name]
	return d, ok
}

// StreamIndicatorNames lists the indicators available on stream intervals.
func StreamIndicatorNames() string {
	names := make([]string, 0, len(streamIndicators))
	for n := range streamIndicators {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// NewIndicator builds the incremental indicator for a validated spec.
func NewIndicator(spec IndicatorSpec) (Indicator, error) {
	def, ok := streamIndicators[spec.Name]
	if !ok {
		return nil, fmt.Errorf("indicator %q is not available on stream intervals", spec.Name)
	}
	return def.New(func(n string) int { return int(spec.Param(n)) }, spec.Param), nil
}

// ring is a fixed-size window of the latest closes.
type ring struct {
	buf  []float64
	head int
	n    int
}

func newRing(size int) *ring { return &ring{buf: make([]float64, size)} }

// push appends v and returns the value it evicted, if the ring was full.
func (r *ring) push(v float64) (old float64, evicted bool) {
	if r.n == len(r.buf) {
		old, evicted = r.buf[r.head], true
	} else {
		r.n++
	}
	r.buf[r.head] = v
	r.head = (r.head + 1) % len(r.buf)
	return old, evicted
}

func (r *ring) full() bool { return r.n == len(r.buf) }

// oldest returns the oldest value still in the window.
func (r *ring) oldest() float64 {
	if r.n < len(r.buf) {
		return r.buf[0]
	}
	return r.buf[r.head]
}

// each visits the window, oldest first.
func (r *ring) each(f func(float64)) {
	start := 0
	if r.n == len(r.buf) {
		start = r.head
	}
	for i := 0; i < r.n; i++ {
		f(r.buf[(start+i)%len(r.buf)])
	}
}

type sma struct {
	win *ring
	sum float64
	// pushes since the running sum was last rebuilt; rebuilding bounds the
	// floating-point drift of add/subtract over a long-lived stream.
	sinceRebuild int
}

func newSMA(n int) *sma { return &sma{win: newRing(n)} }

func (s *sma) Push(c float64) {
	old, ev := s.win.push(c)
	s.sum += c
	if ev {
		s.sum -= old
	}
	if s.sinceRebuild++; s.sinceRebuild >= 4096 {
		s.sinceRebuild, s.sum = 0, 0
		s.win.each(func(v float64) { s.sum += v })
	}
}

func (s *sma) mean() (float64, bool) {
	if !s.win.full() {
		return 0, false
	}
	return s.sum / float64(s.win.n), true
}

func (s *sma) Value(string) (float64, bool) { return s.mean() }

// ema is seeded with the SMA of its first n inputs.
type ema struct {
	n     int
	k     float64
	seen  int
	sum   float64
	value float64
}

func newEMA(n int) *ema { return &ema{n: n, k: 2 / (float64(n) + 1)} }

func (e *ema) push(v float64) {
	e.seen++
	switch {
	case e.seen < e.n:
		e.sum += v
	case e.seen == e.n:
		e.value = (e.sum + v) / float64(e.n)
	default:
		e.value += e.k * (v - e.value)
	}
}

func (e *ema) ready() bool { return e.seen >= e.n }

type single struct{ ema *ema }

func (s *single) Push(c float64) { s.ema.push(c) }
func (s *single) Value(string) (float64, bool) {
	return s.ema.value, s.ema.ready()
}

// rsi is Wilder's RSI: the first average is a plain mean of n changes.
type rsi struct {
	n        int
	seen     int // closes seen
	prev     float64
	avgGain  float64
	avgLoss  float64
	sumGain  float64
	sumLoss  float64
	hasValue bool
}

func (r *rsi) Push(c float64) {
	r.seen++
	if r.seen == 1 {
		r.prev = c
		return
	}
	gain, loss := 0.0, 0.0
	if d := c - r.prev; d > 0 {
		gain = d
	} else {
		loss = -d
	}
	r.prev = c
	n := float64(r.n)
	switch changes := r.seen - 1; {
	case changes < r.n:
		r.sumGain += gain
		r.sumLoss += loss
	case changes == r.n:
		r.avgGain = (r.sumGain + gain) / n
		r.avgLoss = (r.sumLoss + loss) / n
		r.hasValue = true
	default:
		r.avgGain = (r.avgGain*(n-1) + gain) / n
		r.avgLoss = (r.avgLoss*(n-1) + loss) / n
	}
}

func (r *rsi) Value(string) (float64, bool) {
	if !r.hasValue {
		return 0, false
	}
	if r.avgGain+r.avgLoss == 0 {
		return 0, true // flat series: TA-Lib reports 0
	}
	return 100 * r.avgGain / (r.avgGain + r.avgLoss), true
}

// roc is the percentage change against the close n candles ago.
type roc struct{ win *ring }

func (r *roc) Push(c float64) { r.win.push(c) }

func (r *roc) Value(string) (float64, bool) {
	if !r.win.full() {
		return 0, false
	}
	base := r.win.oldest()
	if base == 0 {
		return 0, false
	}
	last := r.win.buf[(r.win.head-1+len(r.win.buf))%len(r.win.buf)]
	return (last/base - 1) * 100, true
}

// macd keeps the fast EMA silent until the slow one is seeded, so both start
// on the same candle (the fast seed is the SMA of the last `fast` closes of
// the slow seed window).
type macd struct {
	fastN, slowN int
	seen         int
	fastSeed     *ring
	fast, slow   *ema
	signal       *ema
	line         float64
}

func newMACD(fast, slow, signal int) *macd {
	if fast > slow {
		fast, slow = slow, fast
	}
	return &macd{fastN: fast, slowN: slow, fastSeed: newRing(fast), fast: newEMA(fast), slow: newEMA(slow), signal: newEMA(signal)}
}

func (m *macd) Push(c float64) {
	m.seen++
	m.slow.push(c)
	switch {
	case m.seen < m.slowN:
		m.fastSeed.push(c)
		return
	case m.seen == m.slowN:
		m.fastSeed.push(c)
		m.fastSeed.each(m.fast.push) // seeds the fast EMA with its SMA
	default:
		m.fast.push(c)
	}
	m.line = m.fast.value - m.slow.value
	m.signal.push(m.line)
}

func (m *macd) Value(output string) (float64, bool) {
	if !m.signal.ready() {
		return 0, false
	}
	switch output {
	case "macd_signal":
		return m.signal.value, true
	case "macd_hist":
		return m.line - m.signal.value, true
	default:
		return m.line, true
	}
}

// bbands uses the population standard deviation around an SMA.
type bbands struct {
	win *ring
	sd  float64
}

func (b *bbands) Push(c float64) { b.win.push(c) }

func (b *bbands) Value(output string) (float64, bool) {
	if !b.win.full() {
		return 0, false
	}
	n := float64(b.win.n)
	var sum float64
	b.win.each(func(v float64) { sum += v })
	mean := sum / n
	var sq float64
	b.win.each(func(v float64) { sq += (v - mean) * (v - mean) })
	dev := b.sd * math.Sqrt(sq/n)
	switch output {
	case "middle_band":
		return mean, true
	case "lower_band":
		return mean - dev, true
	default:
		return mean + dev, true
	}
}
