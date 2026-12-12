// Package daily evaluates rules on closed daily candles: backtests over the
// last N trading days and the worker that fires daily rules as days close.
// All of its data comes from the Twelve Data REST API through a cache built
// so that a symbol costs the same credits no matter how many users watch it.
package daily

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // exchange timezones must resolve on any host

	"tdalert/app/market"
	"tdalert/app/twelvedata"
)

// historySize is how many daily candles one request brings: the longest
// backtest plus room for the candle that sets the starting state.
const historySize = 260

// MaxDays is the longest backtest window.
const MaxDays = 250

// fundamentalsTTL keeps fundamentals fresher than the one day the task asks.
const fundamentalsTTL = 12 * time.Hour

// API is the part of the Twelve Data client the daily domain uses.
type API interface {
	TimeSeries(ctx context.Context, symbol, interval string, size int, extra url.Values) (twelvedata.Meta, []twelvedata.Bar, error)
	Indicator(ctx context.Context, name, symbol, interval, query string, size int) ([]twelvedata.Point, error)
	Document(ctx context.Context, endpoint, symbol string) (any, error)
}

// Candle is one closed daily candle.
type Candle struct {
	Date  string
	Close float64
}

type candles struct {
	list []Candle // closed only, oldest first
}

// memo caches fetched values until they expire and makes concurrent callers
// of the same key share one fetch, so N users asking for the same symbol
// spend one credit. A fetch that fails is remembered only if it says until
// when (see refused); otherwise the next caller tries again.
type memo[T any] struct {
	mu    sync.Mutex
	cells map[string]*cell[T]
	max   int
}

type cell[T any] struct {
	ready chan struct{}
	val   T
	err   error
	exp   time.Time
}

func newMemo[T any](max int) *memo[T] { return &memo[T]{cells: make(map[string]*cell[T]), max: max} }

func (m *memo[T]) get(key string, now time.Time, fetch func() (T, time.Time, error)) (T, error) {
	m.mu.Lock()
	c, ok := m.cells[key]
	if ok {
		select {
		case <-c.ready:
			if !now.Before(c.exp) { // expired, or a failure that must not be remembered
				ok = false
			}
		default: // someone is fetching it right now
		}
	}
	if !ok {
		if len(m.cells) >= m.max {
			m.evict(now)
		}
		c = &cell[T]{ready: make(chan struct{})}
		m.cells[key] = c
		m.mu.Unlock()
		// Waiters must be released even if the fetch panics.
		defer close(c.ready)
		c.err = errors.New("fetch did not finish")
		c.val, c.exp, c.err = fetch()
		return c.val, c.err
	}
	m.mu.Unlock()
	<-c.ready
	return c.val, c.err
}

// evict drops expired entries and, if that is not enough, arbitrary ones:
// memory stays bounded and the worst case is refetching.
func (m *memo[T]) evict(now time.Time) {
	for k, c := range m.cells {
		select {
		case <-c.ready:
			if !now.Before(c.exp) {
				delete(m.cells, k)
			}
		default:
		}
	}
	for k, c := range m.cells {
		if len(m.cells) < m.max*9/10 {
			return
		}
		select {
		case <-c.ready:
			delete(m.cells, k)
		default:
		}
	}
}

// refusedTTL is how long an answer like "unknown symbol" or "not in your
// plan" is remembered. Asking again on every pass would spend a credit each
// time to hear the same thing.
const refusedTTL = 10 * time.Minute

// refused returns until when err should be remembered: for a while if the
// API itself rejected the request, not at all for anything transient.
func refused(err error, now time.Time) time.Time {
	var apiErr *twelvedata.APIError
	if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != 429 {
		return now.Add(refusedTTL)
	}
	return time.Time{}
}

// shared detaches a fetch from the caller that happened to start it: other
// callers wait on the same fetch and must not fail because the first one
// hung up. The fetch keeps its own deadline.
func shared(ctx context.Context) context.Context {
	out, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	context.AfterFunc(out, cancel) // release the timer once the deadline passes
	return out
}

// isCurrency reports whether the instrument trades every calendar day with
// candles that close at 00:00 UTC (forex and crypto).
func isCurrency(meta twelvedata.Meta) bool { return strings.Contains(meta.Type, "Currency") }

func location(meta twelvedata.Meta) *time.Location {
	if meta.ExchangeTimezone != "" {
		if loc, err := time.LoadLocation(meta.ExchangeTimezone); err == nil {
			return loc
		}
	}
	return time.UTC
}

// sessionEndHour is the local hour after which an exchange's daily candle
// is treated as closed. It is deliberately late: counting an open candle as
// closed would fire alerts on a price that is not final.
const sessionEndHour = 18

// openDate returns the first date that is NOT closed yet: candles dated
// earlier are final. Forex and crypto close at 00:00 UTC; exchanges close in
// the evening of their own timezone.
func openDate(meta twelvedata.Meta, now time.Time) string {
	if isCurrency(meta) {
		return now.UTC().Format(time.DateOnly)
	}
	local := now.In(location(meta))
	if local.Hour() >= sessionEndHour {
		local = local.AddDate(0, 0, 1)
	}
	return local.Format(time.DateOnly)
}

// nextClose is when a new daily candle can become final: cached daily data
// stays valid until then, so a symbol costs its credits once per day.
func nextClose(meta twelvedata.Meta, now time.Time) time.Time {
	if isCurrency(meta) {
		return now.UTC().Truncate(24 * time.Hour).Add(24*time.Hour + time.Minute)
	}
	local := now.In(location(meta))
	end := time.Date(local.Year(), local.Month(), local.Day(), sessionEndHour, 1, 0, 0, local.Location())
	if !local.Before(end) {
		end = end.AddDate(0, 0, 1)
	}
	return end
}

// Data fetches and caches what daily rules read.
type Data struct {
	api        API
	now        func() time.Time
	series     *memo[seriesEntry]
	indicators *memo[map[string]twelvedata.Point]
	documents  *memo[any]
}

type seriesEntry struct {
	meta    twelvedata.Meta
	candles candles
}

// NewData creates the cache in front of the API.
func NewData(api API, now func() time.Time) *Data {
	return &Data{
		api:        api,
		now:        now,
		series:     newMemo[seriesEntry](20_000),
		indicators: newMemo[map[string]twelvedata.Point](40_000),
		documents:  newMemo[any](20_000),
	}
}

func (d *Data) seriesFor(ctx context.Context, symbol string) (seriesEntry, error) {
	now := d.now()
	return d.series.get(symbol, now, func() (seriesEntry, time.Time, error) {
		meta, bars, err := d.api.TimeSeries(shared(ctx), symbol, market.Daily, historySize, nil)
		if err != nil {
			return seriesEntry{}, refused(err, now), err
		}
		open := openDate(meta, now)
		entry := seriesEntry{meta: meta}
		for i := len(bars) - 1; i >= 0; i-- { // the API sends newest first
			if date := bars[i].Datetime; len(date) >= 10 && date[:10] < open {
				entry.candles.list = append(entry.candles.list, Candle{Date: date[:10], Close: bars[i].Close})
			}
		}
		return entry, nextClose(meta, now), nil
	})
}

// indicatorFor returns the indicator's values by date.
func (d *Data) indicatorFor(ctx context.Context, symbol string, spec market.IndicatorSpec, meta twelvedata.Meta) (map[string]twelvedata.Point, error) {
	now := d.now()
	return d.indicators.get(symbol+"\x00"+spec.Key(), now, func() (map[string]twelvedata.Point, time.Time, error) {
		points, err := d.api.Indicator(shared(ctx), spec.Name, symbol, market.Daily, spec.Query, historySize)
		if err != nil {
			return nil, refused(err, now), err
		}
		byDate := make(map[string]twelvedata.Point, len(points))
		for _, p := range points {
			if len(p.Datetime) >= 10 {
				byDate[p.Datetime[:10]] = p
			}
		}
		return byDate, nextClose(meta, now), nil
	})
}

// documentFor returns a fundamentals document, or nil when the API has none
// for the symbol (for example earnings of an ETF): the absence is cached too,
// so it does not cost a credit on every evaluation.
func (d *Data) documentFor(ctx context.Context, endpoint, symbol string) (any, error) {
	now := d.now()
	return d.documents.get(endpoint+"\x00"+symbol, now, func() (any, time.Time, error) {
		doc, err := d.api.Document(shared(ctx), endpoint, symbol)
		var apiErr *twelvedata.APIError
		if errors.As(err, &apiErr) && apiErr.Code != 401 && apiErr.Code != 403 && !refused(err, now).IsZero() {
			// The API has no such data for this symbol: that is an answer.
			return nil, now.Add(fundamentalsTTL), nil
		}
		if err != nil {
			return nil, time.Time{}, err // transient or a key problem: ask again next time
		}
		return doc, now.Add(fundamentalsTTL), nil
	})
}
