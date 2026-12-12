package twelvedata

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"tdalert/app/market"
)

// Socket keeps one connection to the price WebSocket alive and subscribed to
// exactly the wanted symbols. It reconnects on its own: after a restart or a
// network cut the stream is back within a few seconds.
type Socket struct {
	key    string
	url    string
	onTick func(market.Tick)

	mu     sync.Mutex
	wanted map[string]struct{}
	wake   chan struct{}

	Connected  atomic.Bool
	Reconnects atomic.Int64
	Ticks      atomic.Int64
	lastTick   atomic.Int64 // unix nanoseconds
}

// NewSocket creates the socket; Run starts it.
func NewSocket(key, url string, onTick func(market.Tick)) *Socket {
	if url == "" {
		url = "wss://ws.twelvedata.com/v1/quotes/price"
	}
	return &Socket{key: key, url: url, onTick: onTick, wanted: make(map[string]struct{}), wake: make(chan struct{}, 1)}
}

// Watch adds a symbol. It never blocks: the subscription is sent by the
// connection loop.
func (s *Socket) Watch(symbol string) {
	s.mu.Lock()
	s.wanted[symbol] = struct{}{}
	s.mu.Unlock()
	s.poke()
}

// Unwatch removes a symbol.
func (s *Socket) Unwatch(symbol string) {
	s.mu.Lock()
	delete(s.wanted, symbol)
	s.mu.Unlock()
	s.poke()
}

func (s *Socket) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// LastTick is when the last price arrived.
func (s *Socket) LastTick() time.Time {
	if n := s.lastTick.Load(); n > 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// Wanted is the number of symbols that should be subscribed.
func (s *Socket) Wanted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.wanted)
}

// Run connects and reconnects until ctx ends.
func (s *Socket) Run(ctx context.Context) {
	backoff := 250 * time.Millisecond
	for ctx.Err() == nil {
		started := time.Now()
		err := s.session(ctx)
		s.Connected.Store(false)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 30*time.Second {
			backoff = 250 * time.Millisecond
		}
		slog.Warn("twelvedata ws: disconnected, reconnecting", "err", err, "in", backoff)
		s.Reconnects.Add(1)
		if sleepCtx(ctx, backoff) != nil {
			return
		}
		backoff = min(backoff*2, 5*time.Second)
	}
}

type wsCommand struct {
	Action string `json:"action"`
	Params struct {
		Symbols string `json:"symbols"`
	} `json:"params"`
}

func (s *Socket) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, s.url, &websocket.DialOptions{
		HTTPHeader: http.Header{"X-TD-APIKEY": {s.key}},
	})
	dialCancel()
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	s.Connected.Store(true)
	slog.Info("twelvedata ws: connected")

	go s.maintain(ctx, conn, cancel)

	for {
		// Heartbeats answer every 10 s, so 30 s of silence means a dead link.
		readCtx, readCancel := context.WithTimeout(ctx, 30*time.Second)
		_, data, err := conn.Read(readCtx)
		readCancel()
		if err != nil {
			return err
		}
		s.handle(data)
	}
}

// maintain keeps the subscriptions equal to the wanted set and sends the
// heartbeat the API asks for.
func (s *Socket) maintain(ctx context.Context, conn *websocket.Conn, cancel context.CancelFunc) {
	defer cancel()
	subscribed := make(map[string]struct{})
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	send := func(action string, symbols []string) error {
		for len(symbols) > 0 {
			n := min(len(symbols), 100)
			cmd := wsCommand{Action: action}
			cmd.Params.Symbols = strings.Join(symbols[:n], ",")
			symbols = symbols[n:]
			raw, _ := json.Marshal(cmd)
			wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, raw)
			wcancel()
			if err != nil {
				return err
			}
		}
		return nil
	}
	for {
		s.mu.Lock()
		var add, drop []string
		for sym := range s.wanted {
			if _, ok := subscribed[sym]; !ok {
				add = append(add, sym)
			}
		}
		for sym := range subscribed {
			if _, ok := s.wanted[sym]; !ok {
				drop = append(drop, sym)
			}
		}
		s.mu.Unlock()
		sort.Strings(add)
		if send("subscribe", add) != nil || send("unsubscribe", drop) != nil {
			return
		}
		for _, sym := range add {
			subscribed[sym] = struct{}{}
		}
		for _, sym := range drop {
			delete(subscribed, sym)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-heartbeat.C:
			wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, []byte(`{"action":"heartbeat"}`))
			wcancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *Socket) handle(data []byte) {
	var msg struct {
		Event     string  `json:"event"`
		Symbol    string  `json:"symbol"`
		Price     float64 `json:"price"`
		Timestamp float64 `json:"timestamp"`
		Status    string  `json:"status"`
		Message   string  `json:"message"`
		Fails     []struct {
			Symbol string `json:"symbol"`
		} `json:"fails"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return
	}
	switch msg.Event {
	case "price":
		if msg.Symbol == "" || msg.Price <= 0 || msg.Timestamp <= 0 {
			return
		}
		ts := time.Unix(0, int64(msg.Timestamp*1e9)).UTC()
		if msg.Timestamp > 1e11 { // milliseconds
			ts = time.UnixMilli(int64(msg.Timestamp)).UTC()
		}
		s.Ticks.Add(1)
		s.lastTick.Store(time.Now().UnixNano())
		s.onTick(market.Tick{Symbol: msg.Symbol, Price: msg.Price, TS: ts})
	case "subscribe-status":
		if len(msg.Fails) > 0 {
			failed := make([]string, 0, len(msg.Fails))
			for _, f := range msg.Fails {
				failed = append(failed, f.Symbol)
			}
			slog.Warn("twelvedata ws: symbols not available on the stream", "symbols", strings.Join(failed, ","))
		}
	case "error":
		slog.Warn("twelvedata ws: error event", "message", msg.Message)
	}
}
