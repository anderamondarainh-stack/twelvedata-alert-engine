package stream

import (
	"context"
	"log/slog"
	"net/url"
	"time"

	"tdalert/app/market"
	"tdalert/app/twelvedata"
)

// warmSize is how many candles a new series is warmed up with: enough for
// the slow indicators (a 200-period average, a converged RSI or MACD).
const warmSize = 500

// Worker connects the engine to Twelve Data: it subscribes the WebSocket to
// the symbols that have rules and warms new candle series from /time_series.
// It implements Feed.
type Worker struct {
	socket *twelvedata.Socket
	rest   *twelvedata.Client
	engine *Engine
	warm   chan warmRequest
}

type warmRequest struct {
	symbol string
	iv     market.Interval
}

// NewWorker creates the worker. Attach it to an engine with Bind.
func NewWorker(socket *twelvedata.Socket, rest *twelvedata.Client) *Worker {
	return &Worker{socket: socket, rest: rest, warm: make(chan warmRequest, 8192)}
}

// Bind sets the engine that receives warm-up candles.
func (w *Worker) Bind(e *Engine) { w.engine = e }

// Watch implements Feed.
func (w *Worker) Watch(symbol string) { w.socket.Watch(symbol) }

// Unwatch implements Feed.
func (w *Worker) Unwatch(symbol string) { w.socket.Unwatch(symbol) }

// Warm implements Feed. It is called on a shard goroutine, so it only queues.
func (w *Worker) Warm(symbol string, iv market.Interval) {
	if !w.rest.HasKey() {
		return
	}
	select {
	case w.warm <- warmRequest{symbol, iv}:
	default:
		slog.Warn("warm-up queue full, series will warm up from ticks", "symbol", symbol, "interval", iv.Name)
	}
}

// Run serves the WebSocket and the warm-up queue until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	for i := 0; i < 4; i++ {
		go w.warmLoop(ctx)
	}
	w.socket.Run(ctx)
}

func (w *Worker) warmLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-w.warm:
			candles, err := w.history(ctx, req)
			if err != nil {
				slog.Warn("warm-up failed, series will warm up from ticks", "symbol", req.symbol, "interval", req.iv.Name, "err", err)
				continue
			}
			w.engine.Seed(req.symbol, req.iv, candles)
		}
	}
}

func (w *Worker) history(ctx context.Context, req warmRequest) ([]market.Candle, error) {
	_, bars, err := w.rest.TimeSeries(ctx, req.symbol, req.iv.Name, warmSize, url.Values{"timezone": {"UTC"}})
	if err != nil {
		return nil, err
	}
	candles := make([]market.Candle, 0, len(bars))
	for i := len(bars) - 1; i >= 0; i-- { // the API sends newest first
		start, err := time.Parse("2006-01-02 15:04:05", bars[i].Datetime)
		if err != nil {
			continue
		}
		candles = append(candles, market.Candle{Start: start, Close: bars[i].Close})
	}
	return candles, nil
}
