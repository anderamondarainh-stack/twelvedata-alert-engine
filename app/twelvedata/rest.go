// Package twelvedata is the only place that talks to the Twelve Data API:
// REST with a per-minute credit budget, and the price WebSocket.
package twelvedata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNoKey is returned when a REST call is needed and no API key is set.
var ErrNoKey = errors.New("no Twelve Data API key is configured (set TD_API_KEY)")

// APIError is an error answered by the API itself (bad symbol, bad
// parameter, data not available for the plan...). It is not retried.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Twelve Data API error %d: %s", e.Code, e.Message)
}

// Client is a REST client. Every call costs one credit and goes through the
// budget, so the engine as a whole never exceeds its credits per minute.
type Client struct {
	key     string
	base    string
	http    *http.Client
	budget  *budget
	Calls   atomic.Int64 // credits spent since start
	Limited atomic.Int64 // times the API answered 429
}

// NewClient creates a client. creditsPerMinute is the budget of the plan.
func NewClient(key, base string, creditsPerMinute int) *Client {
	if base == "" {
		base = "https://api.twelvedata.com"
	}
	return &Client{
		key:    key,
		base:   base,
		http:   &http.Client{Timeout: 20 * time.Second},
		budget: newBudget(creditsPerMinute, time.Now, sleepCtx),
	}
}

// HasKey reports whether REST calls are possible.
func (c *Client) HasKey() bool { return c.key != "" }

// Budget returns the credits used in the current minute and the limit.
func (c *Client) Budget() (used, limit int) { return c.budget.usage() }

// Get calls an endpoint and returns the body of a successful answer. On 429
// it waits for the next minute before trying again, as the API asks.
func (c *Client) Get(ctx context.Context, endpoint string, q url.Values) ([]byte, error) {
	if c.key == "" {
		return nil, ErrNoKey
	}
	u := c.base + "/" + endpoint + "?" + q.Encode()
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if err := c.budget.acquire(ctx); err != nil {
			return nil, err
		}
		c.Calls.Add(1)
		body, status, err := c.do(ctx, u)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err := sleepCtx(ctx, time.Duration(attempt+1)*300*time.Millisecond); err != nil {
				return nil, err
			}
			continue
		}
		var envelope struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		}
		// Arrays and other shapes simply fail to decode into the envelope.
		_ = json.Unmarshal(body, &envelope)
		code := envelope.Code
		if status != http.StatusOK && code == 0 {
			code = status
		}
		switch {
		case code == http.StatusTooManyRequests:
			c.Limited.Add(1)
			c.budget.exhaust()
			lastErr = &APIError{Code: code, Message: envelope.Message}
			slog.Warn("twelvedata: out of credits for this minute, waiting for the next one", "endpoint", endpoint)
		case code >= 500:
			lastErr = &APIError{Code: code, Message: envelope.Message}
			if err := sleepCtx(ctx, time.Duration(attempt+1)*300*time.Millisecond); err != nil {
				return nil, err
			}
		case envelope.Status == "error" || code >= 400:
			return nil, &APIError{Code: code, Message: envelope.Message}
		default:
			return body, nil
		}
	}
	return nil, fmt.Errorf("twelvedata: %s failed after retries: %w", endpoint, lastErr)
}

func (c *Client) do(ctx context.Context, u string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "apikey "+c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		// Never log the URL-wrapped error as is: keep the key out of logs.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, fmt.Errorf("twelvedata: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("twelvedata: reading response: %w", err)
	}
	return body, resp.StatusCode, nil
}

// Bar is one candle of /time_series. Datetime is "2006-01-02" for daily
// candles and "2006-01-02 15:04:05" for intraday ones.
type Bar struct {
	Datetime string
	Close    float64
}

// Meta is the part of the series metadata the engine uses.
type Meta struct {
	Type             string `json:"type"`
	ExchangeTimezone string `json:"exchange_timezone"`
}

// TimeSeries returns candles, newest first, as the API sends them.
func (c *Client) TimeSeries(ctx context.Context, symbol, interval string, size int, extra url.Values) (Meta, []Bar, error) {
	q := url.Values{"symbol": {symbol}, "interval": {interval}, "outputsize": {strconv.Itoa(size)}}
	for k, v := range extra {
		q[k] = v
	}
	body, err := c.Get(ctx, "time_series", q)
	if err != nil {
		return Meta{}, nil, err
	}
	var out struct {
		Meta   Meta `json:"meta"`
		Values []struct {
			Datetime string `json:"datetime"`
			Close    string `json:"close"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Meta{}, nil, fmt.Errorf("twelvedata: unexpected time_series response: %w", err)
	}
	bars := make([]Bar, 0, len(out.Values))
	for _, v := range out.Values {
		cl, err := strconv.ParseFloat(v.Close, 64)
		if err != nil {
			continue
		}
		bars = append(bars, Bar{Datetime: v.Datetime, Close: cl})
	}
	return out.Meta, bars, nil
}

// Point is one row of an indicator endpoint. First is the name of the first
// line in the response, which is the default when a rule gives no "output".
type Point struct {
	Datetime string
	First    string
	Lines    map[string]float64
}

// Indicator calls a technical indicator endpoint; query carries the
// indicator's own parameters untouched.
func (c *Client) Indicator(ctx context.Context, name, symbol, interval, query string, size int) ([]Point, error) {
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	q.Set("symbol", symbol)
	q.Set("interval", interval)
	q.Set("outputsize", strconv.Itoa(size))
	body, err := c.Get(ctx, name, q)
	if err != nil {
		return nil, err
	}
	var out struct {
		Values []json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("twelvedata: unexpected %s response: %w", name, err)
	}
	points := make([]Point, 0, len(out.Values))
	for _, raw := range out.Values {
		p, err := parsePoint(raw)
		if err != nil {
			return nil, fmt.Errorf("twelvedata: unexpected %s response: %w", name, err)
		}
		points = append(points, p)
	}
	return points, nil
}

// parsePoint walks the object in document order, because "the first line" is
// a property of the order the API wrote the keys in.
func parsePoint(raw json.RawMessage) (Point, error) {
	p := Point{Lines: make(map[string]float64, 4)}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return p, errors.New("indicator value is not an object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return p, err
		}
		key, _ := keyTok.(string)
		var val any
		if err := dec.Decode(&val); err != nil {
			return p, err
		}
		if key == "datetime" {
			p.Datetime, _ = val.(string)
			continue
		}
		num, ok := toFloat(val)
		if !ok {
			continue
		}
		if p.First == "" {
			p.First = key
		}
		p.Lines[key] = num
	}
	return p, nil
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

// Lookup walks a dotted path through decoded JSON: a number in the path is
// an array index. The value must be a number or a numeric string.
func Lookup(doc any, path []string) (float64, bool) {
	cur := doc
	for _, seg := range path {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return 0, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(node) {
				return 0, false
			}
			cur = node[i]
		default:
			return 0, false
		}
	}
	return toFloat(cur)
}

// Document fetches a fundamentals endpoint for a symbol as decoded JSON.
func (c *Client) Document(ctx context.Context, endpoint, symbol string) (any, error) {
	body, err := c.Get(ctx, endpoint, url.Values{"symbol": {symbol}})
	if err != nil {
		return nil, err
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("twelvedata: unexpected %s response: %w", endpoint, err)
	}
	return doc, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// budget spends at most perMinute credits in each wall-clock minute, the
// unit the API accounts in. When the minute is used up, callers wait for the
// next one instead of failing or retrying right away.
type budget struct {
	mu        sync.Mutex
	perMinute int
	minute    int64
	used      int
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
}

func newBudget(perMinute int, now func() time.Time, sleep func(context.Context, time.Duration) error) *budget {
	if perMinute < 1 {
		perMinute = 1
	}
	return &budget{perMinute: perMinute, now: now, sleep: sleep}
}

func (b *budget) roll(now time.Time) {
	if m := now.Unix() / 60; m != b.minute {
		b.minute, b.used = m, 0
	}
}

func (b *budget) acquire(ctx context.Context) error {
	for {
		b.mu.Lock()
		now := b.now()
		b.roll(now)
		if b.used < b.perMinute {
			b.used++
			b.mu.Unlock()
			return nil
		}
		next := time.Unix((b.minute+1)*60, 0).Add(100 * time.Millisecond)
		b.mu.Unlock()
		if err := b.sleep(ctx, next.Sub(now)); err != nil {
			return err
		}
	}
}

// exhaust marks the current minute as spent (the API said 429).
func (b *budget) exhaust() {
	b.mu.Lock()
	b.roll(b.now())
	b.used = b.perMinute
	b.mu.Unlock()
}

func (b *budget) usage() (used, limit int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll(b.now())
	return b.used, b.perMinute
}
