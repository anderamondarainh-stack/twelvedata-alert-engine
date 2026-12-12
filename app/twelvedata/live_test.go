package twelvedata_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"

	"tdalert/app/market"
	"tdalert/app/twelvedata"
)

// TestIndicatorsMatchTheAPI compares the engine's incremental indicators,
// fed with candles from /time_series, against the API's own indicator
// endpoints on the same candles. It needs the network and a key, so it only
// runs when asked:
//
//	TD_LIVE=1 TD_API_KEY=... go test ./app/twelvedata -run MatchTheAPI -v
func TestIndicatorsMatchTheAPI(t *testing.T) {
	if os.Getenv("TD_LIVE") == "" {
		t.Skip("set TD_LIVE=1 and TD_API_KEY to compare against the live API")
	}
	symbol := "EUR/USD"
	if s := os.Getenv("TD_SYMBOL"); s != "" {
		symbol = s
	}
	ctx := context.Background()
	c := twelvedata.NewClient(os.Getenv("TD_API_KEY"), "", 8)
	_, bars, err := c.TimeSeries(ctx, symbol, "1day", 500, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := func(name string, v float64) market.ParamValue { return market.ParamValue{Name: name, Value: v} }
	for _, tc := range []struct {
		spec  market.IndicatorSpec
		query string
		lines []string
	}{
		{market.IndicatorSpec{Name: "sma", Params: []market.ParamValue{p("time_period", 20)}}, "time_period=20", []string{"sma"}},
		{market.IndicatorSpec{Name: "ema", Params: []market.ParamValue{p("time_period", 9)}}, "time_period=9", []string{"ema"}},
		{market.IndicatorSpec{Name: "rsi", Params: []market.ParamValue{p("time_period", 14)}}, "time_period=14", []string{"rsi"}},
		{market.IndicatorSpec{Name: "roc", Params: []market.ParamValue{p("time_period", 9)}}, "time_period=9", []string{"roc"}},
		{market.IndicatorSpec{Name: "macd", Params: []market.ParamValue{p("fast_period", 12), p("slow_period", 26), p("signal_period", 9)}}, "", []string{"macd", "macd_signal", "macd_hist"}},
		{market.IndicatorSpec{Name: "bbands", Params: []market.ParamValue{p("time_period", 20), p("sd", 2)}}, "", []string{"upper_band", "middle_band", "lower_band"}},
	} {
		points, err := c.Indicator(ctx, tc.spec.Name, symbol, "1day", tc.query, 30)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]twelvedata.Point{}
		for _, pt := range points {
			want[pt.Datetime] = pt
		}
		ind, err := market.NewIndicator(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		compared, worst := 0, 0.0
		for i := len(bars) - 1; i >= 0; i-- { // oldest first
			ind.Push(bars[i].Close)
			pt, ok := want[bars[i].Datetime]
			if !ok {
				continue
			}
			for _, line := range tc.lines {
				got, ok := ind.Value(line)
				if !ok {
					t.Errorf("%s %s: no value on %s", tc.spec.Name, line, bars[i].Datetime)
					continue
				}
				// Relative to the price scale for lines that hover around zero.
				scale := math.Max(math.Abs(pt.Lines[line]), 1e-9)
				if line == "macd" || line == "macd_signal" || line == "macd_hist" || line == "roc" {
					scale = math.Max(scale, bars[i].Close*0.001)
				}
				diff := math.Abs(got-pt.Lines[line]) / scale
				worst = math.Max(worst, diff)
				compared++
				if diff > 0.005 {
					t.Errorf("%s %s on %s: engine %v, API %v (%.3f%% off, limit 0.5%%)", tc.spec.Name, line, bars[i].Datetime, got, pt.Lines[line], diff*100)
				}
			}
		}
		if compared == 0 {
			t.Errorf("%s: no common candles to compare", tc.spec.Name)
		}
		fmt.Printf("%-7s %3d values compared against the API, worst difference %.5f%%\n", tc.spec.Name, compared, worst*100)
	}
}
