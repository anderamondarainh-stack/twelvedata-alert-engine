package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tdalert/internal/model"
)

func TestParseTickTwelveDataWS(t *testing.T) {
	msg := `{"event":"price","symbol":"AAPL","currency":"USD","exchange":"NASDAQ","type":"Common Stock","timestamp":1735689600,"price":200.99,"day_volume":12345678}`
	tk, ok, err := ParseTick([]byte(msg))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if tk.Symbol != "AAPL" || tk.Price != 200.99 || tk.Volume != 12345678 {
		t.Fatalf("bad tick %+v", tk)
	}
	if !tk.EventTime.Equal(time.Unix(1735689600, 0)) {
		t.Fatalf("bad time %v", tk.EventTime)
	}
}

func TestParseTickStringPriceAndMillis(t *testing.T) {
	tk, ok, err := ParseTick([]byte(`{"symbol":"EUR/USD","price":"1.0842","timestamp":1735689600123}`))
	if err != nil || !ok || tk.Price != 1.0842 {
		t.Fatalf("tick=%+v ok=%v err=%v", tk, ok, err)
	}
	if tk.EventTime.UnixMilli() != 1735689600123 {
		t.Fatalf("bad millis %v", tk.EventTime)
	}
}

func TestParseTickSkipsControlEvents(t *testing.T) {
	for _, m := range []string{`{"event":"heartbeat","status":"ok"}`, `{"event":"subscribe-status","status":"ok","success":[],"fails":[]}`} {
		if _, ok, err := ParseTick([]byte(m)); ok || err != nil {
			t.Fatalf("%s: ok=%v err=%v", m, ok, err)
		}
	}
}

func TestHTTPIngestNDJSONAndArray(t *testing.T) {
	var mu sync.Mutex
	var got []model.Tick
	h := HTTPIngest(func(tk model.Tick) { mu.Lock(); got = append(got, tk); mu.Unlock() }, "secret")

	body := "{\"symbol\":\"A\",\"price\":1}\n{\"event\":\"heartbeat\"}\n{\"symbol\":\"B\",\"price\":\"2\"}\n"
	req := httptest.NewRequest(http.MethodPost, "/ingest", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accepted":2`) {
		t.Fatalf("ndjson: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/ingest", strings.NewReader(` [{"symbol":"C","price":3}]`))
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accepted":1`) {
		t.Fatalf("array: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/ingest", strings.NewReader(`{"symbol":"D","price":4}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	if len(got) != 3 {
		t.Fatalf("got %d ticks", len(got))
	}
}

func TestRESTPollerBatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "apikey k" || r.URL.Query().Get("apikey") != "" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"AAPL":{"price":"200.5"},"BTC/USD":{"price":"97000.1"}}`))
	}))
	defer srv.Close()
	var got []model.Tick
	p := TwelveDataREST{APIKey: "k", Symbols: []string{"AAPL", "BTC/USD"}, BaseURL: srv.URL, Client: srv.Client()}
	if err := p.poll(context.Background(), func(tk model.Tick) { got = append(got, tk) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d ticks", len(got))
	}
	if iv := p.Interval(); iv < 15*time.Second || iv > 17*time.Second {
		t.Fatalf("interval %v for 2 symbols at 8 credits/min", iv)
	}
}
