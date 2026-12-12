package market

import (
	"math"
	"testing"
	"time"
)

func spec(name, output string, params ...ParamValue) IndicatorSpec {
	return IndicatorSpec{Name: name, Interval: "1min", Output: output, Params: params}.Sealed()
}

func feed(t *testing.T, s IndicatorSpec, closes ...float64) Indicator {
	t.Helper()
	ind, err := NewIndicator(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range closes {
		ind.Push(c)
	}
	return ind
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }

func TestIndicatorsWarmUpThenMatchHandComputedValues(t *testing.T) {
	period := func(n float64) ParamValue { return ParamValue{"time_period", n} }

	sma := feed(t, spec("sma", "sma", period(3)), 1, 2)
	if _, ok := sma.Value("sma"); ok {
		t.Error("sma(3) has a value after 2 candles")
	}
	sma.Push(6)
	if v, ok := sma.Value("sma"); !ok || !near(v, 3) {
		t.Errorf("sma(3) of 1,2,6 = %v %v, want 3", v, ok)
	}
	sma.Push(10)
	if v, _ := sma.Value("sma"); !near(v, 6) {
		t.Errorf("sma(3) of 2,6,10 = %v, want 6", v)
	}

	// EMA(3): seed = mean(2,4,6) = 4, k = 0.5; then 4+0.5*(8-4) = 6; then 6+0.5*(4-6) = 5.
	ema := feed(t, spec("ema", "ema", period(3)), 2, 4, 6, 8, 4)
	if v, ok := ema.Value("ema"); !ok || !near(v, 5) {
		t.Errorf("ema(3) = %v %v, want 5", v, ok)
	}

	// RSI(2) over 10, 11, 10, 12: changes +1, -1 -> avg gain 0.5, avg loss 0.5;
	// then +2 -> gain (0.5+2)/2 = 1.25, loss 0.25 -> 100*1.25/1.5.
	rsi := feed(t, spec("rsi", "rsi", period(2)), 10, 11)
	if _, ok := rsi.Value("rsi"); ok {
		t.Error("rsi(2) has a value after one change")
	}
	rsi.Push(10)
	if v, ok := rsi.Value("rsi"); !ok || !near(v, 50) {
		t.Errorf("rsi(2) = %v %v, want 50", v, ok)
	}
	rsi.Push(12)
	if v, _ := rsi.Value("rsi"); !near(v, 100*1.25/1.5) {
		t.Errorf("rsi(2) = %v, want %v", v, 100*1.25/1.5)
	}

	roc := feed(t, spec("roc", "roc", period(2)), 100, 105, 110)
	if v, ok := roc.Value("roc"); !ok || !near(v, 10) {
		t.Errorf("roc(2) = %v %v, want 10", v, ok)
	}

	// Bollinger(2, sd 2) of 1, 3: mean 2, population deviation 1.
	bb := feed(t, spec("bbands", "upper_band", period(2), ParamValue{"sd", 2}), 1, 3)
	for line, want := range map[string]float64{"upper_band": 4, "middle_band": 2, "lower_band": 0} {
		if v, ok := bb.Value(line); !ok || !near(v, want) {
			t.Errorf("bbands %s = %v %v, want %v", line, v, ok, want)
		}
	}

	// MACD(2,3,2): both EMAs start on the 3rd candle.
	// closes 1,2,3,4,5: slow seed mean(1,2,3)=2, fast seed mean(2,3)=2.5 -> line 0.5
	// 4: fast 2.5+2/3*1.5=3.5, slow 2+0.5*2=3 -> 0.5 ; signal seed mean(0.5,0.5)=0.5
	// 5: fast 3.5+2/3*1.5=4.5, slow 3+0.5*2=4 -> 0.5 ; signal 0.5, hist 0
	macd := feed(t, spec("macd", "macd", ParamValue{"fast_period", 2}, ParamValue{"slow_period", 3}, ParamValue{"signal_period", 2}), 1, 2, 3)
	if _, ok := macd.Value("macd"); ok {
		t.Error("macd has a value before the signal line is seeded")
	}
	macd.Push(4)
	macd.Push(5)
	for line, want := range map[string]float64{"macd": 0.5, "macd_signal": 0.5, "macd_hist": 0} {
		if v, ok := macd.Value(line); !ok || !near(v, want) {
			t.Errorf("macd %s = %v %v, want %v", line, v, ok, want)
		}
	}
}

// A long-lived SMA must not drift away from the true mean of its window.
func TestSMADoesNotDrift(t *testing.T) {
	ind := feed(t, spec("sma", "sma", ParamValue{"time_period", 50}))
	var window []float64
	x := 1.0
	for i := 0; i < 200_000; i++ {
		x = math.Mod(x*1.000173+0.3371, 977) + 0.01
		ind.Push(x)
		window = append(window, x)
		if len(window) > 50 {
			window = window[1:]
		}
	}
	var sum float64
	for _, v := range window {
		sum += v
	}
	if got, _ := ind.Value("sma"); math.Abs(got-sum/50) > 1e-9 {
		t.Errorf("sma drifted: got %.12f, want %.12f", got, sum/50)
	}
}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestSeriesClosesACandleOnTheFirstTickOfALaterInterval(t *testing.T) {
	iv, _ := StreamInterval("1min")
	s := NewSeries(iv)
	sm := spec("sma", "sma", ParamValue{"time_period", 2})
	if err := s.Ensure(sm); err != nil {
		t.Fatal(err)
	}
	s.Tick(10, at("2026-12-12T15:00:00.120Z"))
	s.Tick(12, at("2026-12-12T15:00:59.999Z"))
	if s.Closed() != 0 {
		t.Fatal("candle closed before the next interval began")
	}
	s.Tick(20, at("2026-12-12T15:01:00.000Z")) // closes 15:00 at 12
	s.Tick(22, at("2026-12-12T15:03:30.000Z")) // closes 15:01 at 20; 15:02 never existed
	if s.Closed() != 2 {
		t.Fatalf("closed candles = %d, want 2 (an interval without ticks has no candle)", s.Closed())
	}
	if v, ok := s.Value(sm); !ok || !near(v, 16) {
		t.Errorf("sma(2) over closed candles = %v %v, want 16 (the open candle must not count)", v, ok)
	}
}

func TestSeedKeepsLiveCandleAndRebuildsIndicators(t *testing.T) {
	iv, _ := StreamInterval("5min")
	s := NewSeries(iv)
	sm := spec("sma", "sma", ParamValue{"time_period", 3})
	_ = s.Ensure(sm)
	now := at("2026-12-12T15:07:00Z")
	s.Tick(50, now) // live candle 15:05
	s.Seed([]Candle{
		{at("2026-12-12T14:50:00Z"), 1}, {at("2026-12-12T14:55:00Z"), 2}, {at("2026-12-12T15:00:00Z"), 3},
		{at("2026-12-12T15:05:00Z"), 999}, // the API's partial view of the live candle: ignored
	}, now)
	if v, ok := s.Value(sm); !ok || !near(v, 2) {
		t.Errorf("after seeding sma(3) = %v %v, want 2", v, ok)
	}
	s.Tick(9, at("2026-12-12T15:10:00Z")) // closes the live candle at 50
	if v, _ := s.Value(sm); !near(v, (2+3+50)/3.0) {
		t.Errorf("after the live candle closed sma(3) = %v, want %v", v, (2+3+50)/3.0)
	}
}

func TestSeriesHistoryIsBounded(t *testing.T) {
	iv, _ := StreamInterval("1min")
	s := NewSeries(iv)
	start := at("2026-01-01T00:00:00Z")
	for i := 0; i < 10*historyCap; i++ {
		s.Tick(float64(i), start.Add(time.Duration(i)*time.Minute))
	}
	if s.Closed() > 2*historyCap {
		t.Errorf("series remembers %d closes, cap is %d", s.Closed(), 2*historyCap)
	}
}
