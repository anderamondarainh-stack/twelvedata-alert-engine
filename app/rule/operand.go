package rule

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"tdalert/app/market"
)

// Operand is one side of a comparison.
type Operand interface {
	Value(s Snapshot) (float64, bool)
	// Label names the operand in the alert's "values".
	Label() string
}

// operandParser validates the JSON body of an operand and records the market
// data it needs. path is the JSON path, used in error messages.
type operandParser func(body json.RawMessage, path string, needs *Needs) (Operand, error)

// operands is the single place an operand is declared: the key is the JSON
// key that selects it.
var operands map[string]operandParser

func init() {
	operands = map[string]operandParser{
		"value":     parseValue,
		"price":     parsePrice,
		"indicator": parseIndicator,
		"field":     parseField,
	}
}

func operandNames() string { return sortedKeys(operands) }

type constant float64

func (c constant) Value(Snapshot) (float64, bool) { return float64(c), true }
func (c constant) Label() string                  { return "value" }

func parseValue(body json.RawMessage, path string, _ *Needs) (Operand, error) {
	var v float64
	if err := json.Unmarshal(body, &v); err != nil || string(body) == "null" || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("%s: must be a number, for example {\"value\": 1.085}", path)
	}
	return constant(v), nil
}

type price struct{}

func (price) Value(s Snapshot) (float64, bool) { return s.Price() }
func (price) Label() string                    { return "price" }

func parsePrice(body json.RawMessage, path string, _ *Needs) (Operand, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil || len(obj) != 0 {
		return nil, fmt.Errorf("%s: takes no parameters, write {\"price\": {}}", path)
	}
	return price{}, nil
}

type indicator struct{ spec market.IndicatorSpec }

func (i indicator) Value(s Snapshot) (float64, bool) { return s.Indicator(i.spec) }
func (i indicator) Label() string                    { return i.spec.Label() }

// dailyOutputs lists the lines of multi-line indicators served by the API on
// daily candles, so an unknown "output" is rejected when the rule is created.
// Indicators that are not listed are passed through to the API untouched.
var dailyOutputs = map[string][]string{
	"macdext":   {"macd", "macd_signal", "macd_hist"},
	"stoch":     {"slow_k", "slow_d"},
	"stochf":    {"fast_k", "fast_d"},
	"stochrsi":  {"fast_k", "fast_d"},
	"aroon":     {"aroon_down", "aroon_up"},
	"mama":      {"mama", "fama"},
	"ht_phasor": {"in_phase", "quadrature"},
	"ht_sine":   {"ht_sine", "ht_leadsine"},
	"minmax":    {"min", "max"},
}

var indicatorName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func parseIndicator(body json.RawMessage, path string, needs *Needs) (Operand, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf(`%s: must be an object like {"name": "rsi", "interval": "5min", "time_period": 14}`, path)
	}
	str := func(key string, required bool) (string, error) {
		raw, ok := obj[key]
		if !ok {
			if required {
				return "", fmt.Errorf("%s.%s: required", path, key)
			}
			return "", nil
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || (required && s == "") {
			return "", fmt.Errorf("%s.%s: must be a non-empty string", path, key)
		}
		delete(obj, key)
		return s, nil
	}
	name, err := str("name", true)
	if err != nil {
		return nil, err
	}
	name = strings.ToLower(name)
	if !indicatorName.MatchString(name) {
		return nil, fmt.Errorf("%s.name: %q is not a valid indicator name", path, name)
	}
	interval, err := str("interval", true)
	if err != nil {
		return nil, err
	}
	output, err := str("output", false)
	if err != nil {
		return nil, err
	}
	spec := market.IndicatorSpec{Name: name, Interval: interval, Output: output}
	def, isStreamIndicator := market.StreamIndicatorDef(name)

	checkOutput := func(lines []string) error {
		if spec.Output == "" {
			spec.Output = lines[0]
			return nil
		}
		for _, l := range lines {
			if l == spec.Output {
				return nil
			}
		}
		return fmt.Errorf("%s.output: unknown output %q for %s; use one of: %s", path, spec.Output, name, strings.Join(lines, ", "))
	}

	if interval == market.Daily {
		if lines, ok := dailyOutputs[name]; ok {
			err = checkOutput(lines)
		} else if isStreamIndicator {
			err = checkOutput(def.Outputs)
		}
		if err != nil {
			return nil, err
		}
		if spec.Query, err = passThroughParams(obj, path); err != nil {
			return nil, err
		}
		spec = spec.Sealed()
		needs.Daily = append(needs.Daily, spec)
		return indicator{spec}, nil
	}

	if _, ok := market.StreamInterval(interval); !ok {
		return nil, fmt.Errorf("%s.interval: unsupported interval %q; supported: %s", path, interval, market.SupportedIntervals())
	}
	if !isStreamIndicator {
		return nil, fmt.Errorf("%s.name: indicator %q is not available on stream intervals, where indicators are computed "+
			"from ticks (supported: %s); any API indicator works with interval %q",
			path, name, market.StreamIndicatorNames(), market.Daily)
	}
	if err := checkOutput(def.Outputs); err != nil {
		return nil, err
	}
	if raw, ok := obj["series_type"]; ok {
		var st string
		if json.Unmarshal(raw, &st) != nil || st != "close" {
			return nil, fmt.Errorf(`%s.series_type: stream indicators are computed on the candle close; omit it or use "close"`, path)
		}
		delete(obj, "series_type")
	}
	for _, p := range def.Params {
		v := p.Default
		if raw, ok := obj[p.Name]; ok {
			if err := json.Unmarshal(raw, &v); err != nil || math.IsNaN(v) || v < p.Min || v > market.MaxPeriod {
				return nil, fmt.Errorf("%s.%s: must be a number between %g and %d (the candles a stream series keeps)", path, p.Name, p.Min, market.MaxPeriod)
			}
			if p.Name != "sd" && v != math.Trunc(v) {
				return nil, fmt.Errorf("%s.%s: must be a whole number", path, p.Name)
			}
			delete(obj, p.Name)
		}
		spec.Params = append(spec.Params, market.ParamValue{Name: p.Name, Value: v})
	}
	if len(obj) > 0 {
		names := make([]string, 0, len(def.Params))
		for _, p := range def.Params {
			names = append(names, p.Name)
		}
		return nil, fmt.Errorf("%s: unknown parameter %s for %s on the stream; it takes: %s",
			path, sortedKeys(obj), name, strings.Join(names, ", "))
	}
	spec = spec.Sealed()
	needs.Stream = append(needs.Stream, spec)
	return indicator{spec}, nil
}

// passThroughParams turns the remaining keys of a daily indicator into the
// canonical query string sent to the API.
func passThroughParams(obj map[string]json.RawMessage, path string) (string, error) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	q := url.Values{}
	for _, k := range keys {
		var v any
		if err := json.Unmarshal(obj[k], &v); err != nil {
			return "", fmt.Errorf("%s.%s: invalid value", path, k)
		}
		switch t := v.(type) {
		case string:
			q.Set(k, t)
		case float64:
			q.Set(k, fmt.Sprintf("%g", t))
		case bool:
			q.Set(k, fmt.Sprintf("%t", t))
		default:
			return "", fmt.Errorf("%s.%s: must be a string, a number or a boolean", path, k)
		}
		if k == "symbol" || k == "apikey" || k == "format" || k == "outputsize" {
			return "", fmt.Errorf("%s.%s: is set by the engine and cannot be a parameter", path, k)
		}
	}
	return q.Encode(), nil
}

type field struct{ path string }

func (f field) Value(s Snapshot) (float64, bool) { return s.Field(f.path) }
func (f field) Label() string                    { return f.path }

var fieldPath = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func parseField(body json.RawMessage, path string, needs *Needs) (Operand, error) {
	var p string
	if err := json.Unmarshal(body, &p); err != nil || !fieldPath.MatchString(p) || len(p) > 200 {
		return nil, fmt.Errorf(`%s: must be "<endpoint>.<path in its response>", for example "statistics.valuations_metrics.trailing_pe" or "earnings.earnings.0.surprise_prc"`, path)
	}
	needs.Fields = append(needs.Fields, p)
	return field{p}, nil
}
