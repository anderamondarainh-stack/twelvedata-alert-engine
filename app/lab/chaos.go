package lab

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"time"

	"tdalert/app/alert"
	"tdalert/app/market"
	"tdalert/app/metrics"
)

// Instance is a running engine as the lab sees it. The lab drives it through
// the same services the HTTP controllers call.
type Instance interface {
	CreateRule(user string, body []byte) (ruleID string, err error)
	DeleteRule(user, ruleID string) error
	Ticks(ticks []market.Tick) error
	Alerts(user string) []alert.Alert
	// Kill stops the engine without flushing or saving anything.
	Kill()
}

// Boot starts an engine on a data directory, restoring whatever is there.
type Boot func(dataDir string) (Instance, error)

// Config sizes one run. The same seed always produces the same market, the
// same rules and the same failures.
type Config struct {
	Seed    int64 `json:"seed"`
	Ticks   int   `json:"ticks"`
	Symbols int   `json:"symbols"`
	Rules   int   `json:"rules"`
	Kills   int   `json:"kills"`
}

// Limits keep a run started from the public dashboard cheap.
func (c *Config) normalize() {
	clamp := func(v *int, def, lo, hi int) {
		if *v == 0 {
			*v = def
		}
		*v = min(max(*v, lo), hi)
	}
	clamp(&c.Ticks, 60_000, 1_000, 400_000)
	clamp(&c.Symbols, 6, 1, 24)
	clamp(&c.Rules, 60, 1, 600)
	if c.Kills < 0 {
		c.Kills = 0
	}
	c.Kills = min(c.Kills, 20)
}

// Report is the audit of a run, live while it runs and final when it ends.
type Report struct {
	Config  Config `json:"config"`
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	Error   string `json:"error,omitempty"`

	TicksSent  int `json:"ticks_sent"`
	Batches    int `json:"batches"`
	RulesLive  int `json:"rules_live"`
	RulesAdded int `json:"rules_added_mid_run"`
	RulesGone  int `json:"rules_deleted_mid_run"`

	// Chaos injected so far.
	Kills              int `json:"kills"`
	TornWrites         int `json:"torn_writes"`
	Retries            int `json:"retried_batches"`
	OutOfOrder         int `json:"out_of_order_batches"`
	ConcurrentRequests int `json:"concurrent_requests"`

	// The audit: what the oracle expects against what the engine stored.
	Expected     int `json:"alerts_expected"`
	Got          int `json:"alerts_got"`
	Lost         int `json:"lost"`
	Duplicated   int `json:"duplicated"`
	Extra        int `json:"extra"`
	BadRejection int `json:"bad_rejections"` // invalid batches accepted, or valid ones refused

	AckP50Ms    float64 `json:"ack_p50_ms"` // request in -> every tick evaluated and alerts durable
	AckP99Ms    float64 `json:"ack_p99_ms"`
	TicksPerSec float64 `json:"ticks_per_second"`
	ElapsedMs   int64   `json:"elapsed_ms"`
	Verdict     string  `json:"verdict"`
}

// Clean reports whether the engine matched the oracle exactly.
func (r Report) Clean() bool {
	return r.Error == "" && r.Lost == 0 && r.Duplicated == 0 && r.Extra == 0 && r.BadRejection == 0
}

// Runner executes runs one at a time and exposes the live report.
type Runner struct {
	boot Boot
	mu   sync.Mutex
	rep  Report
	runs int
}

// NewRunner creates a runner.
func NewRunner(boot Boot) *Runner { return &Runner{boot: boot} }

// Snapshot returns the report of the current or last run.
func (r *Runner) Snapshot() Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rep
}

// ErrBusy is returned when a run is already in progress.
var ErrBusy = errors.New("a chaos run is already in progress; watch it at GET /lab")

// Start launches a run in the background.
func (r *Runner) Start(cfg Config) error {
	cfg.normalize()
	r.mu.Lock()
	if r.rep.Running {
		r.mu.Unlock()
		return ErrBusy
	}
	r.rep = Report{Config: cfg, Running: true, Verdict: "running"}
	r.mu.Unlock()
	go r.execute(cfg)
	return nil
}

// Run executes a run and returns its final report.
func (r *Runner) Run(cfg Config) (Report, error) {
	if err := r.Start(cfg); err != nil {
		return Report{}, err
	}
	for {
		time.Sleep(20 * time.Millisecond)
		if rep := r.Snapshot(); rep.Done {
			return rep, nil
		}
	}
}

func (r *Runner) update(f func(*Report)) {
	r.mu.Lock()
	f(&r.rep)
	r.mu.Unlock()
}

var labUsers = []string{"lab-ana", "lab-bo", "lab-chen"}

type liveRule struct{ user, id string }

type run struct {
	cfg     Config
	rng     *rand.Rand
	inst    Instance
	oracle  *oracle
	symbols []string
	price   map[string]float64
	clock   map[string]time.Time
	rules   []liveRule
	ack     metrics.Histogram
}

func (r *Runner) execute(cfg Config) {
	started := time.Now()
	finish := func(err error) {
		r.update(func(rep *Report) {
			rep.Running, rep.Done = false, true
			rep.ElapsedMs = time.Since(started).Milliseconds()
			switch {
			case err != nil:
				rep.Error, rep.Verdict = err.Error(), "error"
			case rep.Clean():
				rep.Verdict = "clean"
			default:
				rep.Verdict = "violations"
			}
		})
	}
	dir, err := os.MkdirTemp("", "alert-lab-*")
	if err != nil {
		finish(err)
		return
	}
	defer os.RemoveAll(dir)

	x := &run{cfg: cfg, rng: rand.New(rand.NewSource(cfg.Seed)), oracle: newOracle(),
		price: map[string]float64{}, clock: map[string]time.Time{}}
	if x.inst, err = r.boot(dir); err != nil {
		finish(err)
		return
	}
	defer func() { x.inst.Kill() }()

	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for i := 0; i < cfg.Symbols; i++ {
		sym := fmt.Sprintf("%sLAB%d", market.EvalPrefix, i+1)
		x.symbols = append(x.symbols, sym)
		x.price[sym] = 50 * math.Pow(3, x.rng.Float64()*4)
		x.clock[sym] = t0
	}
	for i := 0; i < cfg.Rules; i++ {
		if err := x.addRule(); err != nil {
			finish(err)
			return
		}
	}

	killEvery := math.MaxInt
	if cfg.Kills > 0 {
		killEvery = cfg.Ticks / (cfg.Kills + 1)
	}
	nextKill := killEvery
	var prev []market.Tick
	sent := 0
	for batchNo := 1; sent < cfg.Ticks; batchNo++ {
		batch := x.makeBatch(min(1+x.rng.Intn(300), cfg.Ticks-sent))
		rep := Report{}

		// A client that timed out sends the previous request again.
		if prev != nil && x.rng.Float64() < 0.05 {
			rep.Retries++
			if x.inst.Ticks(prev) == nil {
				// Legal only when no tick of it is older than what the engine
				// has: then it is ordinary input and the oracle gets it too.
				if !replayable(prev) {
					rep.BadRejection++
				}
				x.feedOracle(prev)
			} else if replayable(prev) {
				rep.BadRejection++
			}
		}
		// A request with one tick in the past must be refused as a whole.
		if x.rng.Float64() < 0.05 {
			rep.OutOfOrder++
			poisoned := append(append([]market.Tick{}, batch...), market.Tick{
				Symbol: batch[0].Symbol, Price: batch[0].Price, TS: batch[0].TS.Add(-time.Hour)})
			if x.inst.Ticks(poisoned) == nil {
				rep.BadRejection++
			}
		}

		begin := time.Now()
		if parts := splitBySymbol(batch, x.rng); len(parts) > 1 {
			rep.ConcurrentRequests += len(parts)
			var wg sync.WaitGroup
			errs := make([]error, len(parts))
			for i, part := range parts {
				wg.Add(1)
				go func() { defer wg.Done(); errs[i] = x.inst.Ticks(part) }()
			}
			wg.Wait()
			err = errors.Join(errs...)
		} else {
			err = x.inst.Ticks(batch)
		}
		x.ack.Observe(time.Since(begin))
		if err != nil {
			finish(fmt.Errorf("a valid batch was refused: %w", err))
			return
		}
		x.feedOracle(batch)
		prev = batch
		sent += len(batch)

		// Traders add and remove rules while the market moves.
		if x.rng.Float64() < 0.06 {
			if err := x.addRule(); err != nil {
				finish(err)
				return
			}
			rep.RulesAdded++
		}
		if len(x.rules) > 1 && x.rng.Float64() < 0.03 {
			i := x.rng.Intn(len(x.rules))
			gone := x.rules[i]
			if err := x.inst.DeleteRule(gone.user, gone.id); err != nil {
				finish(err)
				return
			}
			x.oracle.deleteRule(gone.id)
			x.rules = append(x.rules[:i], x.rules[i+1:]...)
			rep.RulesGone++
		}

		// kill -9, sometimes in the middle of a journal write.
		if sent >= nextKill && sent < cfg.Ticks {
			nextKill += killEvery
			x.inst.Kill()
			rep.Kills++
			if x.rng.Intn(2) == 0 {
				rep.TornWrites++
				if err := tearJournal(dir); err != nil {
					finish(err)
					return
				}
			}
			if x.inst, err = r.boot(dir); err != nil {
				finish(fmt.Errorf("engine did not come back after kill: %w", err))
				return
			}
		}

		audit := batchNo%15 == 0 || sent >= cfg.Ticks
		var a auditResult
		if audit {
			a = x.audit()
		}
		r.update(func(live *Report) {
			live.TicksSent, live.Batches, live.RulesLive = sent, batchNo, len(x.rules)
			live.RulesAdded += rep.RulesAdded
			live.RulesGone += rep.RulesGone
			live.Kills += rep.Kills
			live.TornWrites += rep.TornWrites
			live.Retries += rep.Retries
			live.OutOfOrder += rep.OutOfOrder
			live.ConcurrentRequests += rep.ConcurrentRequests
			live.BadRejection += rep.BadRejection
			live.ElapsedMs = time.Since(started).Milliseconds()
			live.TicksPerSec = float64(sent) / time.Since(started).Seconds()
			live.AckP50Ms = float64(x.ack.Quantile(0.5).Microseconds()) / 1000
			live.AckP99Ms = float64(x.ack.Quantile(0.99).Microseconds()) / 1000
			if audit {
				live.Expected, live.Got = a.expected, a.got
				live.Lost, live.Duplicated, live.Extra = a.lost, a.duplicated, a.extra
			}
		})
	}
	finish(nil)
}

// replayable reports whether sending the batch a second time is valid input:
// true only if no symbol appears in it with two different timestamps.
func replayable(batch []market.Tick) bool {
	first := map[string]time.Time{}
	for _, t := range batch {
		if ts, ok := first[t.Symbol]; ok && !ts.Equal(t.TS) {
			return false
		}
		first[t.Symbol] = t.TS
	}
	return true
}

func (x *run) feedOracle(batch []market.Tick) {
	for _, t := range batch {
		x.oracle.tick(t.Symbol, t.Price, t.TS)
	}
}

// makeBatch advances the synthetic market: each symbol is a random walk on
// its own clock, with gaps from 100 ms to a few minutes so candles of every
// interval open, close and sometimes go missing.
func (x *run) makeBatch(n int) []market.Tick {
	batch := make([]market.Tick, 0, n)
	for i := 0; i < n; i++ {
		sym := x.symbols[x.rng.Intn(len(x.symbols))]
		gap := time.Duration(100+x.rng.Intn(9000)) * time.Millisecond
		if x.rng.Intn(200) == 0 {
			gap += time.Duration(x.rng.Intn(400)) * time.Second
		}
		if x.rng.Intn(10) == 0 {
			gap = 0 // two ticks in the same instant are in order
		}
		x.clock[sym] = x.clock[sym].Add(gap)
		x.price[sym] *= math.Exp(x.rng.NormFloat64() * 0.0012)
		batch = append(batch, market.Tick{Symbol: sym, Price: math.Round(x.price[sym]*1e5) / 1e5, TS: x.clock[sym]})
	}
	return batch
}

// splitBySymbol sometimes turns a batch into several requests sent at once.
// Each symbol stays in one request, so per-symbol order is still defined.
func splitBySymbol(batch []market.Tick, rng *rand.Rand) [][]market.Tick {
	if rng.Float64() > 0.3 {
		return nil
	}
	n := 2 + rng.Intn(3)
	assigned := map[string]int{}
	parts := make([][]market.Tick, n)
	for _, t := range batch {
		p, ok := assigned[t.Symbol]
		if !ok {
			p = rng.Intn(n)
			assigned[t.Symbol] = p
		}
		parts[p] = append(parts[p], t)
	}
	out := parts[:0]
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// tearJournal appends half a record, as a kill in the middle of write(2)
// would leave it.
func tearJournal(dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, "journal.jsonl"), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(`{"t":"fire","d":{"alert_id":"a_torn","rule_id":"r_`)
	return errors.Join(err, f.Close())
}

func (x *run) addRule() error {
	user := labUsers[x.rng.Intn(len(labUsers))]
	body := x.randomRule()
	id, err := x.inst.CreateRule(user, body)
	if err != nil {
		return fmt.Errorf("lab rule refused: %w: %s", err, body)
	}
	x.oracle.addRule(id, body)
	x.rules = append(x.rules, liveRule{user, id})
	return nil
}

// randomRule draws a rule that exercises one part of the condition language
// with thresholds close to the market, so it fires and re-arms many times.
func (x *run) randomRule() []byte {
	sym := x.symbols[x.rng.Intn(len(x.symbols))]
	symbols := fmt.Sprintf("%q", sym)
	if other := x.symbols[x.rng.Intn(len(x.symbols))]; other != sym && x.rng.Intn(4) == 0 {
		symbols += fmt.Sprintf(", %q", other)
	}
	level := func() string { return fmt.Sprintf("%.5f", x.price[sym]*(1+x.rng.NormFloat64()*0.004)) }
	price := `{"price": {}}`
	value := func(v string) string { return `{"value": ` + v + `}` }
	ind := func(body string) string { return `{"indicator": {` + body + `}}` }
	cmp := func(l, op, r string) string { return fmt.Sprintf(`{"left": %s, "op": %q, "right": %s}`, l, op, r) }
	pick := func(xs ...string) string { return xs[x.rng.Intn(len(xs))] }
	fast := pick("1min", "5min")

	leaves := []func() string{
		func() string { return cmp(price, pick("gt", "lt", "gte", "lte"), value(level())) },
		func() string { return cmp(price, pick("crosses_above", "crosses_below"), value(level())) },
		func() string {
			return cmp(ind(fmt.Sprintf(`"name": "rsi", "interval": %q, "time_period": %d`, fast, 5+x.rng.Intn(12))),
				pick("lt", "gt"), value(fmt.Sprint(35+x.rng.Intn(30))))
		},
		func() string {
			return cmp(price, pick("crosses_above", "crosses_below", "gt"),
				ind(fmt.Sprintf(`"name": %q, "interval": %q, "time_period": %d`, pick("sma", "ema"), fast, 3+x.rng.Intn(20))))
		},
		func() string {
			return cmp(ind(fmt.Sprintf(`"name": "macd", "interval": "1min", "output": %q`, pick("macd_hist", "macd", "macd_signal"))),
				pick("crosses_above", "gt", "lt"), value("0"))
		},
		func() string {
			return cmp(price, pick("gt", "lt"),
				ind(fmt.Sprintf(`"name": "bbands", "interval": "1min", "time_period": %d, "output": %q`, 8+x.rng.Intn(15), pick("upper_band", "lower_band", "middle_band"))))
		},
		func() string {
			return cmp(ind(fmt.Sprintf(`"name": "roc", "interval": %q, "time_period": %d`, fast, 2+x.rng.Intn(8))),
				pick("gt", "lt"), value(fmt.Sprintf("%.3f", x.rng.NormFloat64()*0.05)))
		},
		func() string {
			return cmp(ind(fmt.Sprintf(`"name": "ema", "interval": "1min", "time_period": %d`, 3+x.rng.Intn(6))),
				pick("crosses_above", "crosses_below"), ind(`"name": "sma", "interval": "15min", "time_period": 4`))
		},
	}
	leaf := func() string { return leaves[x.rng.Intn(len(leaves))]() }
	var cond string
	switch x.rng.Intn(5) {
	case 0:
		cond = fmt.Sprintf(`{"all": [%s, %s]}`, leaf(), leaf())
	case 1:
		cond = fmt.Sprintf(`{"any": [%s, %s]}`, leaf(), leaf())
	case 2:
		cond = fmt.Sprintf(`{"all": [{"any": [%s, %s]}, %s]}`, leaf(), leaf(), leaf())
	default:
		cond = leaf()
	}
	return []byte(fmt.Sprintf(`{"name": "lab", "symbols": [%s], "condition": %s}`, symbols, cond))
}

type auditResult struct{ expected, got, lost, duplicated, extra int }

// audit compares every alert the engine holds with what the oracle expects.
func (x *run) audit() auditResult {
	got := map[oracleKey]int{}
	var res auditResult
	for _, user := range labUsers {
		for _, a := range x.inst.Alerts(user) {
			got[oracleKey{a.RuleID, a.Symbol, a.TriggeredAt.UnixNano()}]++
			res.got++
		}
	}
	for k, want := range x.oracle.expected {
		res.expected += want
		if have := got[k]; have < want {
			res.lost += want - have
		} else {
			res.duplicated += have - want
		}
	}
	for k, have := range got {
		if _, ok := x.oracle.expected[k]; !ok {
			res.extra += have
		}
	}
	return res
}
