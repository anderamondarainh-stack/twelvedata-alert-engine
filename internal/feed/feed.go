// Package feed adapts market data sources into model.Tick values.
//
// The organisers' live feed format is only revealed at 12:12 Dubai time, so
// every source funnels into the same IngestFunc. Adding the real feed on the
// day means writing one adapter that calls ParseTick (or its own parser).
package feed

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"time"

	"tdalert/internal/model"
)

// IngestFunc hands one tick to the engine.
type IngestFunc func(model.Tick)

// wireTick matches Twelve Data's WebSocket "price" event and tolerates the
// REST style where numbers come as strings.
type wireTick struct {
	Event     string      `json:"event"`
	Symbol    string      `json:"symbol"`
	Price     json.Number `json:"price"`
	DayVolume json.Number `json:"day_volume"`
	Timestamp json.Number `json:"timestamp"`
	Seq       uint64      `json:"seq"`
}

// ParseTick decodes one JSON message. ok=false means "not a price event"
// (heartbeat, subscribe-status...) and should be skipped silently.
func ParseTick(b []byte) (t model.Tick, ok bool, err error) {
	var w wireTick
	if err = json.Unmarshal(b, &w); err != nil {
		return t, false, err
	}
	if w.Event != "" && w.Event != "price" {
		return t, false, nil
	}
	if w.Symbol == "" || w.Price == "" {
		return t, false, errors.New("missing symbol or price")
	}
	p, err := w.Price.Float64()
	if err != nil {
		return t, false, err
	}
	t = model.Tick{Symbol: w.Symbol, Price: p, Seq: w.Seq, ReceivedAt: time.Now()}
	if w.DayVolume != "" {
		if v, err := w.DayVolume.Float64(); err == nil {
			t.Volume = v
		}
	}
	if w.Timestamp != "" {
		if f, err := w.Timestamp.Float64(); err == nil {
			t.EventTime = unixToTime(f)
		}
	}
	return t, true, nil
}

// unixToTime accepts seconds (with optional fraction) or milliseconds.
func unixToTime(f float64) time.Time {
	if f > 1e12 {
		return time.UnixMilli(int64(f))
	}
	sec := math.Floor(f)
	return time.Unix(int64(sec), int64((f-sec)*1e9))
}

// HTTPIngest accepts NDJSON (one tick per line) or a JSON array on POST /ingest.
// If token is set, requests must send "Authorization: Bearer <token>".
func HTTPIngest(ingest IngestFunc, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		br := bufio.NewReaderSize(http.MaxBytesReader(w, r.Body, 32<<20), 64<<10)
		first, err := firstByte(br)
		if err != nil && err != io.EOF {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		dec := json.NewDecoder(br)
		accepted, skipped := 0, 0
		handle := func(raw json.RawMessage) {
			t, ok, err := ParseTick(raw)
			if err != nil || !ok {
				skipped++
				return
			}
			ingest(t)
			accepted++
		}
		if err == nil && first == '[' {
			if _, err := dec.Token(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for dec.More() {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				handle(raw)
			}
		} else if err == nil {
			for {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err == io.EOF {
					break
				} else if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				handle(raw)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"accepted": accepted, "skipped": skipped})
	})
}

func firstByte(br *bufio.Reader) (byte, error) {
	for {
		b, err := br.Peek(1)
		if err != nil {
			return 0, err
		}
		switch b[0] {
		case ' ', '\n', '\r', '\t':
			_, _ = br.ReadByte()
			continue
		}
		return b[0], nil
	}
}
