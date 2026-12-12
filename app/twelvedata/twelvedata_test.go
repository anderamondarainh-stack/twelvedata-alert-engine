package twelvedata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock lets the budget be tested without waiting for real minutes.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func TestBudgetWaitsForTheNextMinute(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 12, 15, 0, 40, 0, time.UTC)}
	b := newBudget(3, clock.Now, clock.Sleep)
	for i := 0; i < 3; i++ {
		if err := b.acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(clock.sleeps) != 0 {
		t.Fatalf("slept inside the budget: %v", clock.sleeps)
	}
	if err := b.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] < 20*time.Second || clock.sleeps[0] > 21*time.Second {
		t.Fatalf("4th credit of the minute waited %v, want about 20 s (until 15:01:00)", clock.sleeps)
	}
	if used, limit := b.usage(); used != 1 || limit != 3 {
		t.Errorf("usage in the new minute = %d/%d, want 1/3", used, limit)
	}
	// A 429 from the API spends the rest of the minute.
	b.exhaust()
	if err := b.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(clock.sleeps) != 2 {
		t.Errorf("after a 429 the next call did not wait for the next minute: %v", clock.sleeps)
	}
}

func TestClientOn429WaitsInsteadOfRetryingRightAway(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "apikey k" || r.URL.Query().Has("apikey") {
			t.Errorf("key must travel in the Authorization header only")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"code": 429, "message": "You have run out of API credits for the current minute.", "status": "error"}`)
			return
		}
		fmt.Fprint(w, `{"meta": {"type": "Common Stock", "exchange_timezone": "America/New_York"}, "status": "ok",
			"values": [{"datetime": "2026-12-11", "close": "355.5"}, {"datetime": "2026-12-10", "close": "bad"}, {"datetime": "2026-12-09", "close": "350"}]}`)
	}))
	defer srv.Close()
	clock := &fakeClock{now: time.Date(2026, 12, 12, 15, 0, 10, 0, time.UTC)}
	c := NewClient("k", srv.URL, 610)
	c.budget = newBudget(610, clock.Now, clock.Sleep)

	meta, bars, err := c.TimeSeries(context.Background(), "AAPL", "1day", 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if meta.ExchangeTimezone != "America/New_York" || len(bars) != 2 || bars[0].Close != 355.5 {
		t.Errorf("meta=%+v bars=%+v", meta, bars)
	}
	if calls.Load() != 2 || len(clock.sleeps) != 1 || clock.sleeps[0] < 49*time.Second {
		t.Errorf("calls=%d sleeps=%v, want one wait of about 50 s until the next minute", calls.Load(), clock.sleeps)
	}
	if c.Limited.Load() != 1 || c.Calls.Load() != 2 {
		t.Errorf("counters: limited=%d calls=%d", c.Limited.Load(), c.Calls.Load())
	}
}

func TestClientReportsAPIErrorsWithoutRetrying(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"code": 404, "message": "**symbol** not found: NOPE", "status": "error"}`) // HTTP 200, error in the body
	}))
	defer srv.Close()
	_, err := NewClient("k", srv.URL, 610).Document(context.Background(), "earnings", "NOPE")
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Code != 404 || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
	if _, err := NewClient("", srv.URL, 610).Document(context.Background(), "earnings", "AAPL"); err != ErrNoKey {
		t.Errorf("without a key: %v", err)
	}
}

func TestIndicatorKeepsTheOrderOfLines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/macd" || r.URL.Query().Get("fast_period") != "5" || r.URL.Query().Get("interval") != "1day" {
			t.Errorf("request = %s", r.URL)
		}
		fmt.Fprint(w, `{"status": "ok", "values": [{"datetime": "2026-12-11", "macd": "1.5", "macd_signal": "1.0", "macd_hist": "0.5"}]}`)
	}))
	defer srv.Close()
	points, err := NewClient("k", srv.URL, 610).Indicator(context.Background(), "macd", "AAPL", "1day", "fast_period=5", 10)
	if err != nil || len(points) != 1 {
		t.Fatalf("points=%v err=%v", points, err)
	}
	if p := points[0]; p.First != "macd" || p.Datetime != "2026-12-11" || p.Lines["macd_hist"] != 0.5 {
		t.Errorf("point = %+v", p)
	}
}

func TestLookupWalksObjectsAndArrays(t *testing.T) {
	var doc any
	_ = json.Unmarshal([]byte(`{"earnings": [{"surprise_prc": 6.06, "time": "After Hours"}, {"surprise_prc": "3.6"}], "meta": {"n": null}}`), &doc)
	for path, want := range map[string]float64{"earnings.0.surprise_prc": 6.06, "earnings.1.surprise_prc": 3.6} {
		if got, ok := Lookup(doc, splitPath(path)); !ok || got != want {
			t.Errorf("%s = %v %v, want %v", path, got, ok, want)
		}
	}
	for _, path := range []string{"earnings.2.surprise_prc", "earnings.x", "earnings.0.time", "meta.n", "nope", "earnings.0.surprise_prc.deeper"} {
		if _, ok := Lookup(doc, splitPath(path)); ok {
			t.Errorf("%s resolved to a number", path)
		}
	}
	if _, ok := Lookup(nil, splitPath("a.b")); ok {
		t.Error("a missing document resolved to a number")
	}
}

func splitPath(p string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '.' {
			out = append(out, p[start:i])
			start = i + 1
		}
	}
	return out
}
