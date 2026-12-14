package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"net/http"
	"os"
	"time"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"

	"tdalert/app"
	"tdalert/app/lab"
	"tdalert/app/market"
	"tdalert/app/twelvedata"
)

func init() {
	var f serveFlags
	var offline bool
	c := &cobra.Command{
		Use:   "demo",
		Short: "One command, no API key: the engine, a simulated market for user \"demo\" and the chaos lab on a loop",
		Long: "Runs the engine with a simulated market for user \"demo\" and the chaos lab on a loop.\n" +
			"If TD_API_KEY is set and the API accepts it, the live stream and daily rules are on too.\n" +
			"If the key is missing, refused or the API is unreachable, the demo runs offline.\n" +
			"--offline (or DEMO_OFFLINE=1) skips the API entirely.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			demoMode(offline)
			if !cmd.Flags().Changed("data") {
				dir, err := os.MkdirTemp("", "alert-demo-*")
				if err != nil {
					return err
				}
				defer os.RemoveAll(dir)
				f.dataDir = dir
			}
			return serve(f, func(ctx context.Context, a *app.App, runner *lab.Runner) {
				go demoMarket(ctx, a)
				go demoLab(ctx, runner)
			})
		},
	}
	f.register(c)
	c.Flags().BoolVar(&offline, "offline", env("DEMO_OFFLINE", "") == "1", "never call Twelve Data, even with TD_API_KEY set (env DEMO_OFFLINE=1)")
	root.AddCommand(c)
}

// demoMode decides once, before the engine starts, whether the demo talks to
// Twelve Data. A key that is refused or an API that does not answer within a
// few seconds would otherwise fill the log with reconnects during a live demo,
// so in both cases the key is dropped and the demo runs offline.
func demoMode(offline bool) {
	key := os.Getenv("TD_API_KEY")
	switch {
	case offline:
		os.Unsetenv("TD_API_KEY")
		slog.Info("demo mode: OFFLINE (forced): simulated market + chaos lab, no calls to Twelve Data")
	case key == "":
		slog.Info("demo mode: OFFLINE (TD_API_KEY not set): simulated market + chaos lab, no calls to Twelve Data")
	default:
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := probeTwelveData(ctx, key); err != nil {
			os.Unsetenv("TD_API_KEY")
			slog.Warn("demo mode: OFFLINE (Twelve Data key refused or API unreachable): simulated market + chaos lab", "err", err)
			return
		}
		slog.Info("demo mode: LIVE (Twelve Data key accepted): live stream + daily rules, plus the simulated market and chaos lab")
	}
}

// probeTwelveData checks that both the REST API and the price WebSocket accept
// the key. The public "demo" key, for one, passes REST and is refused by the
// WebSocket. The key travels in headers only, never in a URL or a log line.
func probeTwelveData(ctx context.Context, key string) error {
	if _, err := twelvedata.NewClient(key, "", 10).Get(ctx, "api_usage", nil); err != nil {
		return fmt.Errorf("REST: %w", err)
	}
	conn, _, err := websocket.Dial(ctx, "wss://ws.twelvedata.com/v1/quotes/price", &websocket.DialOptions{
		HTTPHeader: http.Header{"X-TD-APIKEY": {key}},
	})
	if err != nil {
		return fmt.Errorf("WebSocket: %w", err)
	}
	conn.Close(websocket.StatusNormalClosure, "probe")
	return nil
}

var demoSymbols = map[string]float64{"EVAL:BTC/USD": 50_000, "EVAL:ETH/USD": 2_500, "EVAL:EUR/USD": 1.08}

// demoMarket gives user "demo" a few rules and feeds a random walk through
// the eval path, which is the same path live WebSocket ticks take.
func demoMarket(ctx context.Context, a *app.App) {
	const user = "demo"
	if len(a.Rules.List(user)) == 0 {
		rules := []string{
			`{"name": "BTC breaks above 50,050", "symbols": ["EVAL:BTC/USD"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 50050}}}`,
			`{"name": "ETH oversold on 1min RSI", "symbols": ["EVAL:ETH/USD"], "condition": {"left": {"indicator": {"name": "rsi", "interval": "1min", "time_period": 7}}, "op": "lt", "right": {"value": 35}}}`,
			`{"name": "EUR/USD back above its 1min average", "symbols": ["EVAL:EUR/USD"], "condition": {"left": {"price": {}}, "op": "crosses_above", "right": {"indicator": {"name": "sma", "interval": "1min", "time_period": 5}}}}`,
			`{"name": "Any coin drops 0.1% from the open level", "symbols": ["EVAL:BTC/USD", "EVAL:ETH/USD"], "condition": {"any": [{"left": {"price": {}}, "op": "crosses_below", "right": {"value": 49950}}, {"left": {"price": {}}, "op": "crosses_below", "right": {"value": 2497.5}}]}}`,
		}
		for _, body := range rules {
			if _, err := a.Rules.Create(user, []byte(body)); err != nil {
				slog.Error("demo rule refused", "err", err)
			}
		}
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	price := make(map[string]float64, len(demoSymbols))
	for sym, p := range demoSymbols {
		price[sym] = p
	}
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			batch := make([]market.Tick, 0, len(price))
			for sym := range price {
				// A pull towards the start keeps the walk crossing the demo levels.
				price[sym] *= math.Exp(rng.NormFloat64()*0.0004 - 0.02*math.Log(price[sym]/demoSymbols[sym]))
				batch = append(batch, market.Tick{Symbol: sym, Price: math.Round(price[sym]*1e5) / 1e5, TS: now.UTC()})
			}
			if err := a.Eval.Apply(batch); err != nil {
				slog.Warn("demo tick refused", "err", err)
			}
		}
	}
}

// demoLab keeps the chaos lab busy so the dashboard always has an audit.
func demoLab(ctx context.Context, runner *lab.Runner) {
	for seed := int64(1); ctx.Err() == nil; seed++ {
		rep, err := runner.Run(lab.Config{Seed: seed, Ticks: 80_000, Symbols: 6, Rules: 80, Kills: 5})
		if err == nil {
			slog.Info("chaos run finished", "seed", seed, "verdict", rep.Verdict,
				"alerts", rep.Got, "lost", rep.Lost, "duplicated", rep.Duplicated, "extra", rep.Extra,
				"kills", rep.Kills, "ack_p99_ms", fmt.Sprintf("%.2f", rep.AckP99Ms))
		}
		// Someone pressed Run chaos: leave their result on screen for a while.
		pause := 6 * time.Second
		if errors.Is(err, lab.ErrBusy) {
			pause = 45 * time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}
