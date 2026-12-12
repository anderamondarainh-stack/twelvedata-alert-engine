package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tdalert/app/market"
)

type client struct {
	t *testing.T
	h http.Handler
}

func (c client) do(method, path, body string) (int, map[string]any) {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		c.t.Fatalf("%s %s: response is not a JSON object: %q", method, path, rec.Body.String())
	}
	return rec.Code, out
}

func (c client) create(user, body string) string {
	c.t.Helper()
	status, out := c.do("POST", "/users/"+user+"/rules", body)
	if status != 201 {
		c.t.Fatalf("create rule: %d %v", status, out)
	}
	return out["rule_id"].(string)
}

func (c client) ticks(body string) (int, map[string]any) {
	return c.do("POST", "/eval/ticks", `{"ticks": [`+body+`]}`)
}

func (c client) alerts(user string) []map[string]any {
	c.t.Helper()
	_, out := c.do("GET", "/users/"+user+"/alerts", "")
	var list []map[string]any
	for _, a := range out["alerts"].([]any) {
		list = append(list, a.(map[string]any))
	}
	return list
}

func start(t *testing.T, cfg Config) (*App, client) {
	t.Helper()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a, client{t, a.Router()}
}

func tick(symbol string, price float64, ts string) string {
	return fmt.Sprintf(`{"symbol": %q, "price": %v, "timestamp": %q}`, symbol, price, ts)
}

// The organisers' public validation cases, straight from their file.
func TestPublicValidationCases(t *testing.T) {
	raw, err := os.ReadFile("daily/testdata/public_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Validation []struct {
			ID     string          `json:"id"`
			Status int             `json:"expect_status"`
			Body   json.RawMessage `json:"body"`
			Raw    *string         `json:"raw_body"`
		} `json:"validation"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases.Validation) == 0 {
		t.Fatalf("no validation cases: %v", err)
	}
	a, c := start(t, Config{DataDir: t.TempDir()})
	defer a.Close()
	for _, vc := range cases.Validation {
		body := string(vc.Body)
		if vc.Raw != nil {
			body = *vc.Raw
		}
		status, out := c.do("POST", "/users/v/rules", body)
		if status != vc.Status {
			t.Errorf("%s: status %d, want %d (%v)", vc.ID, status, vc.Status, out)
		}
		if status == 400 && out["error"] == "" {
			t.Errorf("%s: 400 without a reason", vc.ID)
		}
		if status == 201 && out["rule_id"] == "" {
			t.Errorf("%s: 201 without rule_id", vc.ID)
		}
	}
}

func TestCRUDAndIsolation(t *testing.T) {
	a, c := start(t, Config{DataDir: t.TempDir()})
	defer a.Close()
	id := c.create("ana", `{"name": "crud", "symbols": ["EUR/USD"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 1e9}}}`)

	_, out := c.do("GET", "/users/ana/rules", "")
	rules := out["rules"].([]any)
	if len(rules) != 1 || rules[0].(map[string]any)["rule_id"] != id || rules[0].(map[string]any)["name"] != "crud" {
		t.Fatalf("list = %v", out)
	}
	if _, out := c.do("GET", "/users/bo/rules", ""); len(out["rules"].([]any)) != 0 {
		t.Error("another user sees the rule")
	}
	if status, _ := c.do("DELETE", "/users/bo/rules/"+id, ""); status != 404 {
		t.Errorf("another user could delete the rule: %d", status)
	}
	if status, _ := c.do("DELETE", "/users/ana/rules/"+id, ""); status != 200 {
		t.Errorf("delete = %d", status)
	}
	if _, out := c.do("GET", "/users/ana/rules", ""); len(out["rules"].([]any)) != 0 {
		t.Error("deleted rule is still listed")
	}
	if status, out := c.do("DELETE", "/users/ana/rules/"+id, ""); status != 404 || out["error"] == nil {
		t.Errorf("second delete = %d %v", status, out)
	}
	if status, out := c.do("GET", "/nope", ""); status != 404 || out["error"] == nil {
		t.Errorf("unknown route = %d %v", status, out)
	}
}

var wireTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

func TestEvalTicksFireExactlyAndAreAllOrNothing(t *testing.T) {
	a, c := start(t, Config{DataDir: t.TempDir()})
	defer a.Close()
	cross := c.create("ana", `{"symbols": ["EVAL:A"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1.085}}}`)
	always := c.create("bo", `{"symbols": ["EVAL:A"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 0}}}`)

	status, out := c.ticks(tick("EVAL:A", 1.0849, "2026-12-12T15:00:00.120Z") + "," + tick("EVAL:A", 1.0852, "2026-12-12T15:00:00.480Z"))
	if status != 200 || out["accepted"] != 2.0 {
		t.Fatalf("ticks = %d %v", status, out)
	}
	got := c.alerts("ana")
	if len(got) != 1 {
		t.Fatalf("crossing alerts = %v", got)
	}
	al := got[0]
	if al["rule_id"] != cross || al["symbol"] != "EVAL:A" || al["triggered_at"] != "2026-12-12T15:00:00.480Z" {
		t.Errorf("alert = %v", al)
	}
	for _, key := range []string{"alert_id", "rule_id", "symbol", "triggered_at", "detected_at", "values"} {
		if al[key] == nil {
			t.Errorf("alert lacks %q", key)
		}
	}
	if !wireTime.MatchString(al["detected_at"].(string)) {
		t.Errorf("detected_at %q is not RFC 3339 with milliseconds", al["detected_at"])
	}
	if al["values"].(map[string]any)["price"] != 1.0852 {
		t.Errorf("values = %v", al["values"])
	}
	if bo := c.alerts("bo"); len(bo) != 1 || bo[0]["rule_id"] != always || bo[0]["triggered_at"] != "2026-12-12T15:00:00.120Z" {
		t.Errorf("always-true rule: %v", bo)
	}

	// One bad tick anywhere in a request rejects all of it.
	for name, body := range map[string]string{
		"out of order":    tick("EVAL:A", 1.09, "2026-12-12T15:00:01Z") + "," + tick("EVAL:A", 1.0, "2026-12-12T15:00:00.100Z"),
		"older than last": tick("EVAL:B", 1, "2026-12-12T15:00:05Z") + "," + tick("EVAL:A", 1.0, "2026-12-12T14:59:00Z"),
		"live symbol":     tick("EVAL:A", 1.0, "2026-12-12T15:00:02Z") + "," + tick("EUR/USD", 1.0, "2026-12-12T15:00:02Z"),
		"no price":        `{"symbol": "EVAL:A", "timestamp": "2026-12-12T15:00:02Z"}`,
		"bad timestamp":   tick("EVAL:A", 1.0, "yesterday"),
	} {
		status, out := c.ticks(body)
		if status != 400 || !strings.HasPrefix(out["error"].(string), "ticks[") {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	// Nothing of the rejected requests was applied: a dip and a second
	// crossing at 15:00:01 are still in order and fire exactly once more.
	status, _ = c.ticks(tick("EVAL:A", 1.08, "2026-12-12T15:00:00.900Z") + "," + tick("EVAL:A", 1.09, "2026-12-12T15:00:01Z"))
	if status != 200 {
		t.Fatalf("valid request after rejected ones = %d", status)
	}
	if got := c.alerts("ana"); len(got) != 2 {
		t.Errorf("crossing alerts after the second crossing = %d, want 2", len(got))
	}
	if bo := c.alerts("bo"); len(bo) != 1 {
		t.Errorf("always-true rule fired %d times, want 1", len(bo))
	}
	// since filters on detected_at.
	if _, out := c.do("GET", "/users/ana/alerts?since=2999-01-01T00:00:00Z", ""); len(out["alerts"].([]any)) != 0 {
		t.Error("since in the future still returns alerts")
	}
	if status, out := c.do("GET", "/users/ana/alerts?since=soon", ""); status != 400 {
		t.Errorf("bad since = %d %v", status, out)
	}
}

func TestIndicatorsOnEvalTicksUseClosedCandlesOnly(t *testing.T) {
	a, c := start(t, Config{DataDir: t.TempDir()})
	defer a.Close()
	// Ticks sent before the rule exists still build candles.
	c.ticks(tick("EVAL:I", 10, "2026-12-12T15:00:10Z"))
	c.create("ana", `{"symbols": ["EVAL:I"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"indicator": {"name": "sma", "interval": "1min", "time_period": 2}}}}`)
	c.ticks(tick("EVAL:I", 20, "2026-12-12T15:01:10Z")) // closes 15:00 at 10: one candle, no SMA(2) yet
	if n := len(c.alerts("ana")); n != 0 {
		t.Fatalf("fired with a single closed candle: %d", n)
	}
	c.ticks(tick("EVAL:I", 30, "2026-12-12T15:02:10Z")) // closes 15:01 at 20: SMA(2) = 15 < 30
	got := c.alerts("ana")
	if len(got) != 1 || got[0]["triggered_at"] != "2026-12-12T15:02:10.000Z" {
		t.Fatalf("alerts = %v", got)
	}
	if v := got[0]["values"].(map[string]any)["sma(1min,time_period=2)"]; v != 15.0 {
		t.Errorf("sma in values = %v, want 15 (the open candle must not count)", v)
	}
}

// kill -9 and relaunch: rules are still there, alerts do not repeat, state
// of eval symbols (candles, indicators, crossings) continues where it was.
func TestRestartKeepsEverythingAndRepeatsNothing(t *testing.T) {
	dir := t.TempDir()
	a, c := start(t, Config{DataDir: dir})
	always := c.create("ana", `{"symbols": ["EVAL:R"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 0}}}`)
	c.create("ana", `{"symbols": ["EVAL:R"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"indicator": {"name": "sma", "interval": "1min", "time_period": 2}}}}`)
	gone := c.create("ana", `{"symbols": ["EVAL:R"], "condition": {"left": {"price": {}}, "op": "lt", "right": {"value": 0}}}`)
	c.do("DELETE", "/users/ana/rules/"+gone, "")
	c.ticks(tick("EVAL:R", 10, "2026-12-12T15:00:10Z") + "," + tick("EVAL:R", 20, "2026-12-12T15:01:10Z") + "," + tick("EVAL:R", 12, "2026-12-12T15:02:10Z"))
	before := c.alerts("ana")
	if len(before) != 1 || before[0]["rule_id"] != always {
		t.Fatalf("before restart: %v", before)
	}

	for round := 1; round <= 2; round++ {
		a.Kill()
		a, c = start(t, Config{DataDir: dir})
		_, out := c.do("GET", "/users/ana/rules", "")
		if n := len(out["rules"].([]any)); n != 2 {
			t.Fatalf("restart %d: %d rules, want 2 (the deleted one must stay deleted)", round, n)
		}
		after := c.alerts("ana")
		if len(after) != len(before) || after[0]["alert_id"] != before[0]["alert_id"] || after[0]["detected_at"] != before[0]["detected_at"] {
			t.Fatalf("restart %d changed the alerts:\nbefore %v\n after %v", round, before, after)
		}
	}
	// SMA(2) of the closed candles 10 and 20 is 15; the last price before the
	// kill was 12. Crossing above 15 now needs the candles and the previous
	// price to have survived both restarts.
	if status, out := c.ticks(tick("EVAL:R", 11, "2026-12-12T15:00:00Z")); status != 400 {
		t.Errorf("tick order was forgotten across restarts: %d %v", status, out)
	}
	c.ticks(tick("EVAL:R", 16, "2026-12-12T15:02:40Z"))
	got := c.alerts("ana")
	if len(got) != 2 || got[1]["triggered_at"] != "2026-12-12T15:02:40.000Z" {
		t.Fatalf("after restart the crossing did not fire exactly once: %v", got)
	}
	a.Close()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Live symbols are not replayed: what survives is whether each rule had
// already fired, so an always-true rule stays silent after a restart and a
// rule that went false is armed again.
func TestRestartRemembersWhichLiveRulesFired(t *testing.T) {
	dir := t.TempDir()
	a, c := start(t, Config{DataDir: dir})
	c.create("ana", `{"symbols": ["BTC/USD"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 100}}}`)
	count := func() int { return len(a.Alerts.Since("ana", time.Time{}, 0)) }
	live := func(price float64) {
		a.Engine.Ingest(market.Tick{Symbol: "BTC/USD", Price: price, TS: time.Now().UTC()})
		a.Engine.Stats() // returns after the shard has processed the tick
	}
	live(150)
	if count() != 1 {
		t.Fatalf("alerts = %d, want 1", count())
	}
	a.Kill()

	a, _ = start(t, Config{DataDir: dir})
	live(160)
	if count() != 1 {
		t.Fatalf("always-true rule fired again after restart: %d alerts", count())
	}
	live(50) // false: armed again, and that must survive the next kill
	a.Kill()

	a, _ = start(t, Config{DataDir: dir})
	live(170)
	if count() != 2 {
		t.Fatalf("re-armed rule did not fire after restart: %d alerts", count())
	}
	a.Close()
}

func TestBacktestSaysWhyItCannotRun(t *testing.T) {
	a, c := start(t, Config{DataDir: t.TempDir()})
	defer a.Close()
	priceOnly := c.create("ana", `{"symbols": ["AAPL"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 1}}}`)
	stream := c.create("ana", `{"symbols": ["EUR/USD"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "5min"}}, "op": "lt", "right": {"value": 30}}}`)
	for path, want := range map[string]int{
		"/users/ana/rules/" + priceOnly + "/backtest?days=30": 503, // no API key in this test
		"/users/ana/rules/" + stream + "/backtest":            400,
		"/users/ana/rules/" + priceOnly + "/backtest?days=0":  400,
		"/users/ana/rules/r_missing/backtest":                 404,
	} {
		if status, out := c.do("GET", path, ""); status != want || out["error"] == nil {
			t.Errorf("%s = %d %v, want %d with a reason", path, status, out, want)
		}
	}
}

// fakeTwelveData is a WebSocket and REST server that behaves like the API as
// far as the engine uses it.
type fakeTwelveData struct {
	t          *testing.T
	mu         sync.Mutex
	subscribed []string
	conns      []*websocket.Conn
	warmups    atomic.Int64
	sessions   atomic.Int64
}

func (f *fakeTwelveData) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/time_series" {
		if r.Header.Get("Authorization") != "apikey test-key" || r.URL.Query().Get("apikey") != "" {
			f.t.Errorf("key must travel in the Authorization header only")
		}
		f.warmups.Add(1)
		// Three closed 1min candles long ago: 10, 20, 30.
		fmt.Fprint(w, `{"meta": {"type": "Digital Currency"}, "status": "ok", "values": [
			{"datetime": "2020-01-01 00:02:00", "close": "30"}, {"datetime": "2020-01-01 00:01:00", "close": "20"}, {"datetime": "2020-01-01 00:00:00", "close": "10"}]}`)
		return
	}
	if r.Header.Get("X-TD-APIKEY") != "test-key" {
		f.t.Errorf("WebSocket dialled without the key header")
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	f.sessions.Add(1)
	f.mu.Lock()
	f.conns = append(f.conns, conn)
	f.mu.Unlock()
	ctx := r.Context()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var cmd struct {
			Action string `json:"action"`
			Params struct {
				Symbols string `json:"symbols"`
			} `json:"params"`
		}
		_ = json.Unmarshal(data, &cmd)
		if cmd.Action != "subscribe" {
			continue
		}
		f.mu.Lock()
		f.subscribed = append(f.subscribed, cmd.Params.Symbols)
		f.mu.Unlock()
		for _, sym := range strings.Split(cmd.Params.Symbols, ",") {
			msg := fmt.Sprintf(`{"event": "price", "symbol": %q, "timestamp": %d, "price": 25}`, sym, time.Now().Unix())
			_ = conn.Write(ctx, websocket.MessageText, []byte(msg))
		}
	}
}

func (f *fakeTwelveData) dropConnections() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.CloseNow()
	}
	f.conns = nil
}

// End to end over a real WebSocket: subscribe on the first rule, fire from a
// streamed price, warm indicators up from /time_series, and come back by
// itself when the connection drops.
func TestLiveStreamOverWebSocket(t *testing.T) {
	fake := &fakeTwelveData{t: t}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	a, c := start(t, Config{DataDir: t.TempDir(), APIKey: "test-key",
		RESTURL: srv.URL, WSURL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); a.Close() }()
	a.Run(ctx)

	c.create("ana", `{"symbols": ["BTC/USD"], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 0}}}`)
	count := func(user string) int { return len(a.Alerts.Since(user, time.Time{}, 0)) }
	waitFor(t, "the first streamed price to fire the rule", func() bool { return count("ana") == 1 })
	al := a.Alerts.Since("ana", time.Time{}, 0)[0]
	if al.Symbol != "BTC/USD" || al.TriggeredAt.After(al.DetectedAt.Time) {
		t.Errorf("alert = %+v", al)
	}

	// SMA(2) warmed up from REST is (20+30)/2 = 25 and the streamed price is
	// 25 too, so "price gte sma" can only be true if the warm-up arrived.
	c.create("bo", `{"symbols": ["ETH/USD"], "condition": {"left": {"price": {}}, "op": "gte", "right": {"indicator": {"name": "sma", "interval": "1min", "time_period": 2}}}}`)
	waitFor(t, "the warm-up request", func() bool { return fake.warmups.Load() == 1 })

	fake.dropConnections()
	waitFor(t, "the reconnection", func() bool { return fake.sessions.Load() >= 2 })
	// After reconnecting, every wanted symbol is subscribed again and its
	// price flows: the warmed-up rule fires, the always-true one does not repeat.
	waitFor(t, "the indicator rule to fire after the reconnection", func() bool { return count("bo") == 1 })
	if count("ana") != 1 {
		t.Errorf("always-true rule repeated after the reconnection: %d", count("ana"))
	}
	bo := a.Alerts.Since("bo", time.Time{}, 0)[0]
	if got := bo.Values["sma(1min,time_period=2)"]; got != 25 {
		t.Errorf("warmed-up sma = %v, want 25", got)
	}
	if st := a.Stats(); !st.Stream.Enabled || st.Stream.Reconnects < 1 || st.Credits.SpentTotal != 1 {
		t.Errorf("stats = %+v", st)
	}
}
