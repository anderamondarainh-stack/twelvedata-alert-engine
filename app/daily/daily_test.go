package daily

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"tdalert/app/alert"
	"tdalert/app/rule"
	"tdalert/app/twelvedata"
)

// The fixtures in testdata are the organisers' public eval files, unchanged:
// public_candles.json has the daily closes and the API's own rsi(14)/sma(20)
// values, public_cases.json the rules and the alerts they must produce.
type fixtures struct {
	Candles map[string][]struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
		RSI   float64 `json:"rsi_14"`
		SMA   float64 `json:"sma_20"`
	} `json:"candles"`
	Earnings map[string]any `json:"earnings"`
}

type evalCase struct {
	ID       string          `json:"id"`
	Rule     json.RawMessage `json:"rule"`
	Days     int             `json:"days"`
	Expected []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

// fakeAPI answers like Twelve Data would on the fixture day, including the
// still-open candle of today that must not count.
type fakeAPI struct {
	fx    fixtures
	today string
	mu    sync.Mutex
	calls map[string]int
}

func (f *fakeAPI) count(key string) {
	f.mu.Lock()
	f.calls[key]++
	f.mu.Unlock()
}

func (f *fakeAPI) meta(symbol string) twelvedata.Meta {
	if strings.Contains(symbol, "/") {
		return twelvedata.Meta{Type: "Physical Currency"}
	}
	return twelvedata.Meta{Type: "Common Stock", ExchangeTimezone: "America/New_York"}
}

func (f *fakeAPI) TimeSeries(_ context.Context, symbol, _ string, _ int, _ url.Values) (twelvedata.Meta, []twelvedata.Bar, error) {
	f.count("time_series " + symbol)
	rows, ok := f.fx.Candles[symbol]
	if !ok {
		return twelvedata.Meta{}, nil, &twelvedata.APIError{Code: 404, Message: "symbol not found"}
	}
	var bars []twelvedata.Bar
	if strings.Contains(symbol, "/") { // forex and crypto already have today's open candle
		bars = append(bars, twelvedata.Bar{Datetime: f.today, Close: 1})
	}
	for i := len(rows) - 1; i >= 0; i-- {
		bars = append(bars, twelvedata.Bar{Datetime: rows[i].Date, Close: rows[i].Close})
	}
	return f.meta(symbol), bars, nil
}

func (f *fakeAPI) Indicator(_ context.Context, name, symbol, _, query string, _ int) ([]twelvedata.Point, error) {
	f.count(name + " " + symbol + " " + query)
	var points []twelvedata.Point
	for _, r := range f.fx.Candles[symbol] {
		var v float64
		switch name + "?" + query {
		case "rsi?time_period=14":
			v = r.RSI
		case "sma?time_period=20":
			v = r.SMA
		default:
			return nil, &twelvedata.APIError{Code: 400, Message: "unexpected indicator in test: " + name + "?" + query}
		}
		points = append(points, twelvedata.Point{Datetime: r.Date, First: name, Lines: map[string]float64{name: v}})
	}
	return points, nil
}

func (f *fakeAPI) Document(_ context.Context, endpoint, symbol string) (any, error) {
	f.count(endpoint + " " + symbol)
	if doc, ok := f.fx.Earnings[symbol]; ok && endpoint == "earnings" {
		return doc, nil
	}
	return nil, &twelvedata.APIError{Code: 404, Message: "no data for this symbol"}
}

func loadJSON(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func newFixtureService(t *testing.T) (*Service, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{today: "2026-12-12", calls: map[string]int{}}
	loadJSON(t, "public_candles.json", &api.fx)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) // the Saturday of the hackathon
	return NewService(NewData(api, func() time.Time { return now })), api
}

// TestPublicCases runs every public daily and fundamentals case of the
// organisers' eval set and requires exactly the expected alerts.
func TestPublicCases(t *testing.T) {
	var cases struct {
		Daily        []evalCase `json:"daily"`
		Fundamentals []evalCase `json:"fundamentals"`
	}
	loadJSON(t, "public_cases.json", &cases)
	svc, _ := newFixtureService(t)
	all := append(cases.Daily, cases.Fundamentals...)
	if len(all) < 16 {
		t.Fatalf("expected the 16 public cases, found %d", len(all))
	}
	for _, c := range all {
		t.Run(c.ID, func(t *testing.T) {
			r, err := rule.Parse(c.Rule)
			if err != nil {
				t.Fatalf("rule refused: %v", err)
			}
			got, err := svc.Backtest(context.Background(), r, c.Days)
			if err != nil {
				t.Fatal(err)
			}
			var have, want []string
			for _, f := range got {
				have = append(have, f.Symbol+" "+f.Date)
			}
			for _, e := range c.Expected {
				want = append(want, e.Symbol+" "+e.Date)
			}
			sort.Strings(have)
			sort.Strings(want)
			if fmt.Sprint(have) != fmt.Sprint(want) {
				t.Errorf("alerts differ\n got: %v\nwant: %v", have, want)
			}
		})
	}
}

// Many users asking about the same symbol must cost the same credits as one.
func TestSharedDataCostsOneCreditPerSeries(t *testing.T) {
	svc, api := newFixtureService(t)
	body := `{"symbols": ["AAPL"], "condition": {"all": [
		{"left": {"indicator": {"name": "rsi", "interval": "1day", "time_period": 14}}, "op": "lt", "right": {"value": 45}},
		{"left": {"field": "earnings.earnings.0.eps_actual"}, "op": "gt", "right": {"field": "earnings.earnings.0.eps_estimate"}}]}}`
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := rule.Parse([]byte(body))
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := svc.Backtest(context.Background(), r, 30); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for key, n := range api.calls {
		if n != 1 {
			t.Errorf("%q fetched %d times for 200 users, want 1", key, n)
		}
	}
	if len(api.calls) != 3 {
		t.Errorf("want 3 API calls (time_series, rsi, earnings), got %v", api.calls)
	}
}

func TestClosedCandleBoundaries(t *testing.T) {
	ny := twelvedata.Meta{Type: "Common Stock", ExchangeTimezone: "America/New_York"}
	fx := twelvedata.Meta{Type: "Digital Currency"}
	at := func(s string) time.Time {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	for _, c := range []struct {
		name string
		meta twelvedata.Meta
		now  string
		open string
	}{
		{"crypto: today is open all day", fx, "2026-12-11T23:59:00Z", "2026-12-11"},
		{"crypto: closes at 00:00 UTC", fx, "2026-12-12T00:00:00Z", "2026-12-12"},
		{"stock: open during the session", ny, "2026-12-11T19:00:00Z", "2026-12-11"}, // 14:00 in New York
		{"stock: closed in the evening", ny, "2026-12-11T23:30:00Z", "2026-12-12"},   // 18:30 in New York
	} {
		if got := openDate(c.meta, at(c.now)); got != c.open {
			t.Errorf("%s: first open date = %s, want %s", c.name, got, c.open)
		}
		if next := nextClose(c.meta, at(c.now)); !next.After(at(c.now)) {
			t.Errorf("%s: cache would already be expired (%s)", c.name, next)
		}
	}
}

type recordingSink struct {
	mu     sync.Mutex
	alerts []alert.Alert
	seen   map[string]bool
}

func (s *recordingSink) FireOnce(a alert.Alert) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[a.ID] {
		return false
	}
	s.seen[a.ID] = true
	s.alerts = append(s.alerts, a)
	return true
}

// The worker fires a daily rule once per closed candle, however many passes
// it makes, and a restart that lost its progress cannot fire it again.
func TestWorkerFiresOncePerCandle(t *testing.T) {
	svc, _ := newFixtureService(t)
	sink := &recordingSink{seen: map[string]bool{}}
	// An always-true condition must fire exactly once, for the last closed candle.
	r, err := rule.Parse([]byte(`{"symbols": ["AAPL", "BTC/USD"], "condition":
		{"left": {"indicator": {"name": "sma", "interval": "1day", "time_period": 20}}, "op": "gt", "right": {"value": 0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.ID, r.UserID = "r_test", "u1"

	w := NewWorker(svc, sink, time.Hour)
	w.RuleAdded(r)
	for i := 0; i < 3; i++ {
		w.pass(context.Background())
	}
	// A new worker without the saved progress is the worst restart case.
	w2 := NewWorker(svc, sink, time.Hour)
	w2.RuleAdded(r)
	w2.pass(context.Background())

	if len(sink.alerts) != 2 {
		t.Fatalf("want one alert per symbol, got %d: %+v", len(sink.alerts), sink.alerts)
	}
	for _, a := range sink.alerts {
		if got := a.TriggeredAt.Format(time.DateOnly); got != "2026-12-11" {
			t.Errorf("%s triggered_at = %s, want the last closed candle 2026-12-11", a.Symbol, got)
		}
	}
}

// A symbol the API refuses costs one credit, not one per rule and per pass;
// a transient failure is not remembered.
func TestRefusalsAreRememberedTransientFailuresAreNot(t *testing.T) {
	svc, api := newFixtureService(t)
	r, err := rule.Parse([]byte(`{"symbols": ["NOPE"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := svc.Backtest(context.Background(), r, 30); err == nil {
			t.Fatal("unknown symbol backtested without error")
		}
	}
	if n := api.calls["time_series NOPE"]; n != 1 {
		t.Errorf("refused symbol fetched %d times, want 1", n)
	}
	if !refused(&twelvedata.APIError{Code: 429}, time.Now()).IsZero() || !refused(context.DeadlineExceeded, time.Now()).IsZero() {
		t.Error("a rate limit or a timeout must be retried, not remembered")
	}
}
