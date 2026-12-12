package stream

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"tdalert/app/alert"
	"tdalert/app/httpx"
	"tdalert/app/market"
)

// KindTicks is the journal record of one accepted eval request.
const KindTicks = "ticks"

// MaxEvalSymbols bounds the distinct eval symbols, and with them the memory
// the public eval endpoint can make the engine hold.
const MaxEvalSymbols = 5_000

// StoredTick is an eval tick as journaled.
type StoredTick struct {
	Symbol string  `json:"s"`
	Price  float64 `json:"p"`
	TS     int64   `json:"t"` // unix nanoseconds
}

// Appender is the part of the journal this package needs.
type Appender interface {
	Append(kind string, v any) error
}

// EvalService feeds eval ticks into the engine. It adds only what the live
// stream does not need: validation of a whole request before any of it is
// applied, and durability, so the state of eval symbols survives a restart
// by replaying their ticks through the same engine.
type EvalService struct {
	engine  *Engine
	journal Appender
	// seq is shared with rule changes: an eval request and a rule change
	// never interleave, so the journal order is the order things happened.
	seq  sync.Locker
	last map[string]time.Time // last tick time per eval symbol; guarded by seq
}

// NewEvalService creates the service.
func NewEvalService(engine *Engine, seq sync.Locker) *EvalService {
	return &EvalService{engine: engine, seq: seq, last: make(map[string]time.Time)}
}

// SetJournal attaches the journal once it is open.
func (s *EvalService) SetJournal(j Appender) { s.journal = j }

// RequestError is a problem with an eval request that the caller can fix.
type RequestError struct{ msg string }

func (e *RequestError) Error() string { return e.msg }

func bad(format string, a ...any) error { return &RequestError{fmt.Sprintf(format, a...)} }

// Decode parses and validates the shape of a request body. Order against
// earlier requests is checked by Apply.
func Decode(body []byte) ([]market.Tick, error) {
	var in struct {
		Ticks *[]struct {
			Symbol    *string         `json:"symbol"`
			Price     *float64        `json:"price"`
			Timestamp json.RawMessage `json:"timestamp"`
		} `json:"ticks"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, bad(`body: invalid JSON (%v); send {"ticks": [{"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"}]}`, err)
	}
	if in.Ticks == nil {
		return nil, bad(`ticks: required; send {"ticks": [{"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"}]}`)
	}
	ticks := make([]market.Tick, 0, len(*in.Ticks))
	for i, t := range *in.Ticks {
		switch {
		case t.Symbol == nil || *t.Symbol == "":
			return nil, bad("ticks[%d].symbol: required", i)
		case !market.IsEval(*t.Symbol) || len(*t.Symbol) > 64 || strings.ContainsAny(*t.Symbol, "\n\r\t"):
			return nil, bad("ticks[%d].symbol: %q is not an eval symbol; this endpoint only takes symbols starting with %q of at most 64 characters (live symbols get their ticks from the WebSocket)", i, *t.Symbol, market.EvalPrefix)
		case t.Price == nil:
			return nil, bad("ticks[%d].price: required, a number", i)
		case math.IsNaN(*t.Price) || math.IsInf(*t.Price, 0):
			return nil, bad("ticks[%d].price: must be a finite number", i)
		case len(t.Timestamp) == 0:
			return nil, bad("ticks[%d].timestamp: required, RFC 3339 such as 2026-12-12T15:00:00.120Z", i)
		}
		raw := strings.Trim(string(t.Timestamp), `"`)
		ts, err := alert.ParseTime(raw)
		if err != nil {
			return nil, bad("ticks[%d].timestamp: %v", i, err)
		}
		if ts.Year() < 1970 || ts.Year() > 2200 {
			return nil, bad("ticks[%d].timestamp: %s is outside the supported range (years 1970 to 2200)", i, raw)
		}
		ticks = append(ticks, market.Tick{Symbol: *t.Symbol, Price: *t.Price, TS: ts.UTC()})
	}
	return ticks, nil
}

// Apply checks the request against the ticks already accepted and, only if
// all of it is valid, journals it and runs it through the engine. When it
// returns, every tick has been evaluated and its alerts are stored.
func (s *EvalService) Apply(ticks []market.Tick) error {
	s.seq.Lock()
	defer s.seq.Unlock()

	pending := make(map[string]time.Time)
	for i, t := range ticks {
		prev, ok := pending[t.Symbol]
		if !ok {
			prev, ok = s.last[t.Symbol]
		}
		if ok && t.TS.Before(prev) {
			return bad("ticks[%d]: %s timestamp %s is before the previous tick (%s); ticks of one symbol must come in timestamp order, nothing from this request was applied",
				i, t.Symbol, t.TS.Format(httpx.TimeLayout), prev.Format(httpx.TimeLayout))
		}
		pending[t.Symbol] = t.TS
	}
	fresh := 0
	for sym := range pending {
		if _, known := s.last[sym]; !known {
			fresh++
		}
	}
	if len(s.last)+fresh > MaxEvalSymbols {
		return bad("ticks: this engine keeps state for at most %d distinct eval symbols and this request would exceed it; reuse existing %s symbols", MaxEvalSymbols, market.EvalPrefix)
	}
	if len(ticks) == 0 {
		return nil
	}
	if s.journal != nil {
		stored := make([]StoredTick, len(ticks))
		for i, t := range ticks {
			stored[i] = StoredTick{Symbol: t.Symbol, Price: t.Price, TS: t.TS.UnixNano()}
		}
		if err := s.journal.Append(KindTicks, stored); err != nil {
			return err
		}
	}
	for sym, ts := range pending {
		s.last[sym] = ts
	}
	s.engine.IngestBatch(ticks)
	return nil
}

// Replay re-applies a journaled request after a restart. Alerts it produces
// again are recognised by their ID and not stored twice.
func (s *EvalService) Replay(stored []StoredTick) {
	ticks := make([]market.Tick, len(stored))
	for i, t := range stored {
		ticks[i] = market.Tick{Symbol: t.Symbol, Price: t.Price, TS: time.Unix(0, t.TS).UTC()}
		s.last[t.Symbol] = ticks[i].TS
	}
	s.engine.IngestBatch(ticks)
}
