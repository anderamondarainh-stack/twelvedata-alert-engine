// Package app wires the domains into one engine. It is the only package that
// knows all of them: what gets journaled, in which order state is restored
// after a restart, and which routes exist.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"tdalert/app/alert"
	"tdalert/app/daily"
	"tdalert/app/httpx"
	"tdalert/app/journal"
	"tdalert/app/market"
	"tdalert/app/rule"
	"tdalert/app/stream"
	"tdalert/app/twelvedata"
)

// Config is everything that can be set from the environment.
type Config struct {
	DataDir          string
	APIKey           string
	RESTURL          string // override for tests
	WSURL            string // override for tests
	CreditsPerMinute int
	Shards           int
	Queue            int
	AlertsPerUser    int
	DailyInterval    time.Duration
}

func (c *Config) defaults() {
	if c.CreditsPerMinute == 0 {
		c.CreditsPerMinute = 610
	}
	if c.Shards == 0 {
		c.Shards = 8
	}
	if c.Queue == 0 {
		c.Queue = 8192
	}
	if c.AlertsPerUser == 0 {
		c.AlertsPerUser = 20_000
	}
	if c.DailyInterval == 0 {
		c.DailyInterval = 5 * time.Minute
	}
}

// App is a running engine.
type App struct {
	cfg     Config
	started time.Time

	Journal *journal.Journal
	Rules   *rule.Service
	Alerts  *alert.Service
	Engine  *stream.Engine
	Eval    *stream.EvalService
	Daily   *daily.Service

	rest        *twelvedata.Client
	socket      *twelvedata.Socket
	feed        *stream.Worker
	dailyWorker *daily.Worker
}

// New restores the engine from its journal and leaves it ready to serve.
//
// Restart order matters and is the reason alerts never repeat:
//  1. Read the journal. Alerts are loaded first, and the last fire/clear of
//     each rule on each live symbol says whether that rule already fired.
//  2. Rewrite the journal without what no longer matters (deleted rules,
//     superseded state) and open it for appending.
//  3. Replay rules and eval ticks in their original order through the same
//     engine that serves live traffic. Eval symbols get their candles,
//     indicators and rule state back; alerts they produce again are
//     recognised by ID and dropped, and an alert that was lost because the
//     process died between a tick and its alert is recorded now.
func New(cfg Config) (*App, error) {
	cfg.defaults()
	a := &App{cfg: cfg, started: time.Now()}
	path := filepath.Join(cfg.DataDir, "journal.jsonl")
	records, err := journal.Read(path)
	if err != nil {
		return nil, fmt.Errorf("reading journal: %w", err)
	}

	seq := &sync.Mutex{}
	a.Alerts = alert.NewService(nil, cfg.AlertsPerUser)
	a.Rules = rule.NewService(seq)
	a.rest = twelvedata.NewClient(cfg.APIKey, cfg.RESTURL, cfg.CreditsPerMinute)
	a.Daily = daily.NewService(daily.NewData(a.rest, time.Now))
	a.dailyWorker = daily.NewWorker(a.Daily, a.Alerts, cfg.DailyInterval)

	// Step 1.
	deleted := make(map[string]bool)
	fired := make(map[string]bool)    // rule+symbol -> condition was true
	lastState := make(map[string]int) // rule+symbol -> index of its last clear/daily record
	stateKey := func(kind, ruleID, symbol string) string { return kind + "\x00" + ruleID + "\x00" + symbol }
	for i, rec := range records {
		switch rec.Kind {
		case rule.KindDelete:
			var d rule.Deleted
			if json.Unmarshal(rec.Data, &d) == nil {
				deleted[d.RuleID] = true
			}
		case alert.KindFire:
			var al alert.Alert
			if json.Unmarshal(rec.Data, &al) == nil {
				a.Alerts.Restore(al)
				k := stateKey(alert.KindClear, al.RuleID, al.Symbol)
				fired[k] = true
				delete(lastState, k) // a later fire supersedes an earlier clear
			}
		case alert.KindClear:
			var cl alert.Cleared
			if json.Unmarshal(rec.Data, &cl) == nil {
				k := stateKey(alert.KindClear, cl.RuleID, cl.Symbol)
				fired[k] = false
				lastState[k] = i
			}
		case daily.KindState:
			var p daily.Progress
			if json.Unmarshal(rec.Data, &p) == nil {
				lastState[stateKey(daily.KindState, p.RuleID, p.Symbol)] = i
			}
		}
	}

	// Step 2.
	isLast := func(key string, i int) bool {
		last, ok := lastState[key]
		return ok && last == i
	}
	keep := make([]journal.Record, 0, len(records))
	for i, rec := range records {
		switch rec.Kind {
		case rule.KindDelete:
			continue
		case rule.KindRule:
			var r rule.Rule
			if json.Unmarshal(rec.Data, &r) != nil || deleted[r.ID] {
				continue
			}
		case alert.KindClear:
			var cl alert.Cleared
			if json.Unmarshal(rec.Data, &cl) != nil || deleted[cl.RuleID] || !isLast(stateKey(alert.KindClear, cl.RuleID, cl.Symbol), i) {
				continue
			}
		case daily.KindState:
			var p daily.Progress
			if json.Unmarshal(rec.Data, &p) != nil || deleted[p.RuleID] || !isLast(stateKey(daily.KindState, p.RuleID, p.Symbol), i) {
				continue
			}
			a.dailyWorker.Restore(p)
		}
		keep = append(keep, rec)
	}
	if a.Journal, err = journal.Open(path, keep); err != nil {
		return nil, fmt.Errorf("opening journal: %w", err)
	}
	a.Alerts.SetJournal(a.Journal)

	var feed stream.Feed
	if cfg.APIKey != "" {
		a.socket = twelvedata.NewSocket(cfg.APIKey, cfg.WSURL, func(t market.Tick) { a.Engine.Ingest(t) })
		a.feed = stream.NewWorker(a.socket, a.rest)
		feed = a.feed
	}
	a.Engine = stream.NewEngine(stream.Options{
		Shards: cfg.Shards, Queue: cfg.Queue, Sink: a.Alerts, Feed: feed,
		Truth: func(ruleID, symbol string) bool { return fired[stateKey(alert.KindClear, ruleID, symbol)] },
	})
	if a.feed != nil {
		a.feed.Bind(a.Engine)
	}
	a.Eval = stream.NewEvalService(a.Engine, seq)
	a.Rules.Subscribe(a.Engine)
	a.Rules.Subscribe(a.dailyWorker)

	// Step 3.
	a.Alerts.BeginReplay()
	var rules, batches int
	for _, rec := range keep {
		switch rec.Kind {
		case rule.KindRule:
			var r rule.Rule
			if err := json.Unmarshal(rec.Data, &r); err != nil {
				continue
			}
			if err := a.Rules.Restore(&r); err != nil {
				slog.Error("rule dropped on restore", "err", err)
				continue
			}
			rules++
		case stream.KindTicks:
			var ticks []stream.StoredTick
			if json.Unmarshal(rec.Data, &ticks) == nil {
				a.Eval.Replay(ticks)
				batches++
			}
		}
	}
	a.Alerts.EndReplay()
	a.Engine.Latency.Reset() // replayed ticks are not traffic

	a.Rules.SetJournal(a.Journal)
	a.Eval.SetJournal(a.Journal)
	a.dailyWorker.SetJournal(a.Journal)
	slog.Info("engine restored", "rules", rules, "alerts", a.Alerts.Total(), "eval_batches", batches,
		"journal_records", len(keep), "took", time.Since(a.started).Round(time.Millisecond))
	return a, nil
}

// Run starts the background workers: the WebSocket feed and the daily pass.
func (a *App) Run(ctx context.Context) {
	if a.feed != nil {
		go a.feed.Run(ctx)
	} else {
		slog.Warn("TD_API_KEY is not set: no live stream, no daily data; POST /eval/ticks and the chaos lab still work")
	}
	if a.rest.HasKey() {
		go a.dailyWorker.Run(ctx)
	}
}

// Close shuts down cleanly.
func (a *App) Close() error {
	a.Engine.Close()
	return a.Journal.Close()
}

// Kill stops the engine the way `kill -9` would, as far as a process can do
// that to itself: nothing is flushed, the journal is simply left as it is.
func (a *App) Kill() {
	a.Journal.Abandon()
	a.Engine.Close()
}

// Router builds the HTTP API. extra lets the caller mount more routes (the
// UI and the chaos lab) without this package depending on them.
func (a *App) Router(extra ...func(gin.IRouter)) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(httpx.Recover(), httpx.Log())
	r.HandleMethodNotAllowed = true
	// Route on the escaped path, so a user ID may contain an encoded slash.
	r.UseRawPath = true
	r.UnescapePathValues = true
	r.NoRoute(func(c *gin.Context) {
		httpx.Error(c, 404, "no such endpoint: "+c.Request.Method+" "+c.Request.URL.Path+"; the API is described at GET /openapi.json")
	})
	r.NoMethod(func(c *gin.Context) {
		httpx.Error(c, 405, "method "+c.Request.Method+" is not allowed on "+c.Request.URL.Path+"; the API is described at GET /openapi.json")
	})

	api := r.Group("", httpx.LimitBody(1<<20))
	rule.NewController(a.Rules).Register(api)
	alert.NewController(a.Alerts).Register(api)
	daily.NewController(a.Daily, a.Rules).Register(api)
	api.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	api.GET("/stats", func(c *gin.Context) { c.JSON(200, a.Stats()) })

	// Eval batches can be large; they get their own body limit.
	stream.NewController(a.Eval).Register(r.Group("", httpx.LimitBody(16<<20)))

	for _, mount := range extra {
		mount(api)
	}
	return r
}

// Stats is the engine's public health and load summary.
type Stats struct {
	UptimeSeconds int64        `json:"uptime_seconds"`
	Rules         int          `json:"rules"`
	Users         int          `json:"users"`
	Alerts        int64        `json:"alerts"`
	Ticks         uint64       `json:"ticks"`
	TicksIgnored  uint64       `json:"ticks_without_rules"`
	Engine        stream.Stats `json:"engine"`
	Latency       LatencyStats `json:"tick_latency_ms"`
	Stream        StreamStats  `json:"stream"`
	Credits       CreditStats  `json:"credits"`
	JournalBytes  int64        `json:"journal_bytes"`
}

// LatencyStats is the time from receiving a tick to having evaluated it.
type LatencyStats struct {
	P50 float64 `json:"p50"`
	P99 float64 `json:"p99"`
	Max float64 `json:"max"`
}

// StreamStats describes the WebSocket feed.
type StreamStats struct {
	Enabled    bool   `json:"enabled"`
	Connected  bool   `json:"connected"`
	Symbols    int    `json:"symbols"`
	Ticks      int64  `json:"ticks"`
	Reconnects int64  `json:"reconnects"`
	LastTick   string `json:"last_tick,omitempty"`
}

// CreditStats describes REST usage against the per-minute budget.
type CreditStats struct {
	UsedThisMinute int   `json:"used_this_minute"`
	PerMinute      int   `json:"per_minute"`
	SpentTotal     int64 `json:"spent_total"`
	RateLimited    int64 `json:"rate_limited"`
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Stats collects the summary.
func (a *App) Stats() Stats {
	rules, users := a.Rules.Count()
	s := Stats{
		UptimeSeconds: int64(time.Since(a.started).Seconds()),
		Rules:         rules,
		Users:         users,
		Alerts:        a.Alerts.Total(),
		Ticks:         a.Engine.Ticks.Load(),
		TicksIgnored:  a.Engine.Dropped.Load(),
		Engine:        a.Engine.Stats(),
		Latency:       LatencyStats{ms(a.Engine.Latency.Quantile(0.5)), ms(a.Engine.Latency.Quantile(0.99)), ms(a.Engine.Latency.Max())},
		JournalBytes:  a.Journal.Size(),
	}
	s.Credits.UsedThisMinute, s.Credits.PerMinute = a.rest.Budget()
	s.Credits.SpentTotal, s.Credits.RateLimited = a.rest.Calls.Load(), a.rest.Limited.Load()
	if a.socket != nil {
		s.Stream = StreamStats{Enabled: true, Connected: a.socket.Connected.Load(), Symbols: a.socket.Wanted(),
			Ticks: a.socket.Ticks.Load(), Reconnects: a.socket.Reconnects.Load()}
		if t := a.socket.LastTick(); !t.IsZero() {
			s.Stream.LastTick = t.UTC().Format(httpx.TimeLayout)
		}
	}
	return s
}
