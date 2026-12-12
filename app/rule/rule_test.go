package rule

import (
	"strings"
	"testing"

	"tdalert/app/market"
)

func TestParseRejectsWithAReasonThatNamesThePath(t *testing.T) {
	cmp := `{"left": {"price": {}}, "op": "gt", "right": {"value": 1}}`
	for _, c := range []struct {
		name, body, want string
	}{
		{"malformed JSON", `{"name": `, "invalid JSON"},
		{"empty symbols", `{"symbols": [], "condition": ` + cmp + `}`, "symbols: at least one"},
		{"symbols not an array", `{"symbols": "EUR/USD", "condition": ` + cmp + `}`, "symbols: must be an array"},
		{"no condition", `{"symbols": ["EUR/USD"]}`, "condition: required"},
		{"unknown operator", `{"symbols": ["EUR/USD"], "condition": {"left": {"price": {}}, "op": "between", "right": {"value": 1}}}`, `condition.op: unknown operator "between"`},
		{"unknown operand", `{"symbols": ["EUR/USD"], "condition": {"left": {"vibes": {}}, "op": "gt", "right": {"value": 1}}}`, `condition.left: unknown operand "vibes"`},
		{"missing right", `{"symbols": ["EUR/USD"], "condition": {"left": {"price": {}}, "op": "gt"}}`, "condition.right: required"},
		{"unsupported interval", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "13min"}}, "op": "lt", "right": {"value": 30}}}`, `unsupported interval "13min"`},
		{"unknown output on the stream", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "macd", "interval": "5min", "output": "nope"}}, "op": "gt", "right": {"value": 0}}}`, `unknown output "nope" for macd; use one of: macd, macd_signal, macd_hist`},
		{"unknown output on daily", `{"symbols": ["AAPL"], "condition": {"left": {"indicator": {"name": "bbands", "interval": "1day", "output": "top"}}, "op": "gt", "right": {"value": 0}}}`, `unknown output "top" for bbands`},
		{"indicator not computable from ticks", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "adx", "interval": "5min"}}, "op": "gt", "right": {"value": 25}}}`, `"adx" is not available on stream intervals`},
		{"bad period", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "sma", "interval": "5min", "time_period": 0}}, "op": "gt", "right": {"value": 1}}}`, "time_period: must be a number between 1 and 400"},
		{"unknown stream parameter", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "sma", "interval": "5min", "speed": 3}}, "op": "gt", "right": {"value": 1}}}`, "unknown parameter speed"},
		{"nested path in the reason", `{"symbols": ["EUR/USD"], "condition": {"all": [` + cmp + `, {"any": [{"left": {"price": {}}, "op": "gt", "right": {"value": "high"}}]}]}}`, "condition.all[1].any[0].right.value: must be a number"},
		{"null constant", `{"symbols": ["EUR/USD"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": null}}}`, "condition.right.value: must be a number"},
		{"period longer than the series", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "sma", "interval": "5min", "time_period": 5000}}, "op": "gt", "right": {"value": 1}}}`, "between 1 and 400"},
		{"empty group", `{"symbols": ["EUR/USD"], "condition": {"all": []}}`, "condition.all: must contain at least one"},
		{"group mixed with comparison keys", `{"symbols": ["EUR/USD"], "condition": {"all": [` + cmp + `], "op": "gt"}}`, `"all" must be the only key`},
		{"bad field path", `{"symbols": ["AAPL"], "condition": {"left": {"field": "trailing_pe"}, "op": "lt", "right": {"value": 30}}}`, `must be "<endpoint>.<path in its response>"`},
		{"stream and daily mixed", `{"symbols": ["AAPL"], "condition": {"all": [{"left": {"indicator": {"name": "rsi", "interval": "5min"}}, "op": "lt", "right": {"value": 30}}, {"left": {"indicator": {"name": "sma", "interval": "1day"}}, "op": "gt", "right": {"value": 1}}]}}`, "mixes stream intervals (5min) with daily data"},
		{"stream and field mixed", `{"symbols": ["AAPL"], "condition": {"all": [{"left": {"indicator": {"name": "rsi", "interval": "1h"}}, "op": "lt", "right": {"value": 30}}, {"left": {"field": "statistics.valuations_metrics.trailing_pe"}, "op": "lt", "right": {"value": 30}}]}}`, "mixes stream intervals (1h) with daily data"},
		{"daily rule on an eval symbol", `{"symbols": ["EVAL:A"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "1day"}}, "op": "lt", "right": {"value": 30}}}`, "has no daily candles"},
	} {
		_, err := Parse([]byte(c.body))
		if err == nil {
			t.Errorf("%s: accepted, want a 400", c.name)
			continue
		}
		if _, ok := err.(*ValidationError); !ok {
			t.Errorf("%s: error is %T, want *ValidationError", c.name, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: reason %q does not contain %q", c.name, err, c.want)
		}
	}
}

func TestParseClassifiesRules(t *testing.T) {
	for _, c := range []struct {
		body         string
		kind         string
		backtestable bool
	}{
		{`{"symbols": ["EUR/USD"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1.085}}}`, Stream, true},
		{`{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "macd", "interval": "1h", "output": "macd_hist"}}, "op": "gt", "right": {"value": 0}}}`, Stream, false},
		{`{"symbols": ["AAPL"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "1day", "time_period": 14}}, "op": "lt", "right": {"value": 30}}}`, Daily, true},
		{`{"symbols": ["AAPL"], "condition": {"left": {"indicator": {"name": "adx", "interval": "1day", "time_period": 14}}, "op": "gt", "right": {"value": 25}}}`, Daily, true},
		{`{"symbols": ["AAPL"], "condition": {"left": {"field": "earnings.earnings.0.surprise_prc"}, "op": "gt", "right": {"value": 0}}}`, Daily, true},
	} {
		r, err := Parse([]byte(c.body))
		if err != nil {
			t.Errorf("%s: %v", c.body, err)
			continue
		}
		if r.Kind != c.kind || r.Backtestable() != c.backtestable {
			t.Errorf("%s: kind=%s backtestable=%v, want %s %v", c.body, r.Kind, r.Backtestable(), c.kind, c.backtestable)
		}
	}
}

func TestIndicatorDefaultsAndPassThrough(t *testing.T) {
	r, err := Parse([]byte(`{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "bbands", "interval": "5min"}}, "op": "gt", "right": {"value": 1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Needs.Stream[0].Label(); got != "bbands(5min,time_period=20,sd=2).upper_band" {
		t.Errorf("default spec = %s", got)
	}
	r, err = Parse([]byte(`{"symbols": ["AAPL"], "condition": {"left": {"indicator": {"name": "stoch", "interval": "1day", "slow_k_period": 3, "fast_k_period": 14, "output": "slow_d"}}, "op": "lt", "right": {"value": 20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Needs.Daily[0].Query; got != "fast_k_period=14&slow_k_period=3" {
		t.Errorf("pass-through query = %q", got)
	}
}

// snap is a hand-written snapshot for semantics tests.
type snap struct {
	price float64
	rsi   float64
	hasRS bool
}

func (s snap) Price() (float64, bool)                         { return s.price, true }
func (s snap) Indicator(market.IndicatorSpec) (float64, bool) { return s.rsi, s.hasRS }
func (s snap) Field(string) (float64, bool)                   { return 0, false }

func fires(t *testing.T, body string, snaps ...snap) []bool {
	t.Helper()
	r, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	st := r.NewState()
	var out []bool
	for _, s := range snaps {
		fired, _ := r.Evaluate(s, st)
		out = append(out, fired)
	}
	return out
}

func same(a, b []bool) bool {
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

func TestFiringSemantics(t *testing.T) {
	px := func(ps ...float64) []snap {
		var out []snap
		for _, p := range ps {
			out = append(out, snap{price: p})
		}
		return out
	}
	T, F := true, false
	for _, c := range []struct {
		name, body string
		in         []snap
		want       []bool
	}{
		{"level fires once and re-arms only after being false",
			`{"symbols": ["X"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 10}}}`,
			px(11, 12, 13, 9, 9, 11, 11), []bool{T, F, F, F, F, T, F}},
		{"no previous tick is not a crossing",
			`{"symbols": ["X"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 10}}}`,
			px(11, 12, 9, 10, 10.5, 11, 9, 11), []bool{F, F, F, F, T, F, F, T}},
		{"crossing from exactly the level counts (previous <= right)",
			`{"symbols": ["X"], "condition": {"left": {"price": {}}, "op": "crosses_below", "right": {"value": 10}}}`,
			px(10, 9, 8, 10, 9), []bool{F, T, F, F, T}},
		{"any fires once while either branch keeps it true",
			`{"symbols": ["X"], "condition": {"any": [{"left": {"price": {}}, "op": "gt", "right": {"value": 10}}, {"left": {"price": {}}, "op": "lt", "right": {"value": 5}}]}}`,
			px(11, 4, 7, 4), []bool{T, F, F, T}},
		{"a crossing inside all is remembered even while the other branch is false",
			`{"symbols": ["X"], "condition": {"all": [{"left": {"indicator": {"name": "rsi", "interval": "5min"}}, "op": "lt", "right": {"value": 40}}, {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 10}}]}}`,
			[]snap{{9, 50, true}, {11, 50, true}, {9, 30, true}, {11, 30, true}, {12, 30, true}}, []bool{F, F, F, T, F}},
		{"an operand without a value makes the comparison false, not an error",
			`{"symbols": ["X"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "5min"}}, "op": "lt", "right": {"value": 40}}}`,
			[]snap{{1, 0, false}, {1, 30, true}, {1, 0, false}, {1, 30, true}}, []bool{F, T, F, T}},
	} {
		if got := fires(t, c.body, c.in...); !same(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}
}
