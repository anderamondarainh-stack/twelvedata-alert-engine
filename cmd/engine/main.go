// Command engine runs the real-time alert engine.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tdalert/internal/api"
	"tdalert/internal/engine"
	"tdalert/internal/feed"
	"tdalert/internal/metrics"
	"tdalert/internal/notify"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func splitSymbols(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = engine.NormSymbol(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	m := metrics.New()
	go m.Run(ctx)

	broker := notify.NewBroker()
	senders := []notify.Sender{broker, notify.LogSender{}}
	if u := env("WEBHOOK_URL", ""); u != "" {
		senders = append(senders, notify.NewWebhookSender(u))
	}
	disp := notify.NewDispatcher(envInt("ALERT_BUFFER", 65536), m, senders...)
	disp.Start(ctx, envInt("WORKERS", 8))

	eng := engine.New(envInt("SHARDS", 8), envInt("QUEUE", 65536), disp, m)
	eng.Start(ctx)

	symbols := splitSymbols(env("SYMBOLS", "AAPL,MSFT,BTC/USD,EUR/USD,ETH/USD"))
	switch mode := env("FEED", "synthetic"); mode {
	case "synthetic":
		go func() {
			err := feed.Synthetic{Symbols: symbols, Rate: envInt("SYNTH_RATE", 2000)}.Run(ctx, eng.Ingest)
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("synthetic feed stopped: %v", err)
			}
		}()
	case "twelvedata_rest":
		go func() {
			p := feed.TwelveDataREST{
				APIKey:        os.Getenv("TD_API_KEY"),
				Symbols:       symbols,
				CreditsPerMin: envInt("TD_CREDITS_PER_MIN", 8),
			}
			log.Printf("twelvedata REST poll every %s for %d symbols", p.Interval(), len(symbols))
			if err := p.Run(ctx, eng.Ingest); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("twelvedata feed stopped: %v", err)
			}
		}()
	case "http":
		log.Printf("feed: waiting for POST /ingest")
	default:
		log.Fatalf("unknown FEED %q", mode)
	}

	// Fail closed: /ingest is only mounted with a token, or when FEED=http is
	// chosen explicitly (e.g. local load tests).
	var ingest http.Handler
	if tok := os.Getenv("INGEST_TOKEN"); tok != "" || env("FEED", "synthetic") == "http" {
		if tok == "" {
			log.Printf("WARNING: /ingest is open (FEED=http without INGEST_TOKEN)")
		}
		ingest = feed.HTTPIngest(eng.Ingest, tok)
	}
	srv := &http.Server{
		Addr: ":" + env("PORT", "8080"),
		Handler: (&api.Server{
			Eng: eng, Disp: disp, Broker: broker, M: m,
			Ingest: ingest,
			Token:  os.Getenv("API_TOKEN"),
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// No WriteTimeout: /events is a long-lived SSE stream.
	}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()
	log.Printf("alert engine listening on %s", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
