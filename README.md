# Alert engine for Twelve Data

A real-time alert engine in Go for the [Twelve Data hackathon, backend track](https://github.com/twelvedata/hackathon-backend). Traders describe market events as rules; the engine watches the market and records each firing **exactly once**, including after `kill -9`.

What is different about it: the engine ships with its own adversary. A **chaos lab** replays a seeded market into a real engine while it is killed, its journal is torn mid-write, and requests are retried, reordered and sent concurrently. An **independent oracle** (a slow, textbook implementation that shares no code with the engine) says which alerts must exist. The dashboard shows the audit live: lost, duplicated, extra.

```
$ go run . chaos
chaos run  seed=1
  market     120000 ticks, 8 symbols, 794 batches, 29642 ticks/s
  rules      149 alive at the end, 54 added and 25 deleted mid-run
  chaos      6 kills (1 with a torn journal write), 41 retried batches,
             31 out-of-order batches, 630 concurrent requests
  audit      15162 alerts expected by the oracle, 15162 stored by the engine
             lost=0  duplicated=0  extra=0  bad_rejections=0
  latency    ack p50 0.00 ms, p99 7.17 ms (request in -> all ticks evaluated, alerts durable)
  verdict    clean  (4048 ms)
```

Four seeds, run again for this README (the same four run in `go test`):

| Seed | Kills (torn writes) | Retried batches | Alerts expected = stored | Lost / duplicated / extra | Ack p99 |
|---|---|---|---|---|---|
| 1 | 6 (1) | 41 | 15162 | 0 / 0 / 0 | 10.24 ms |
| 2 | 6 (4) | 40 | 14115 | 0 / 0 / 0 | 6.14 ms |
| 3 | 6 (3) | 39 | 12541 | 0 / 0 / 0 | 6.14 ms |
| 4 | 6 (1) | 33 | 14986 | 0 / 0 / 0 | 6.14 ms |

The ticks/s figure includes the oracle, the audits and six restarts; the engine alone is in the benchmark below. Latencies were measured on Windows, whose clock ticks in steps of about half a millisecond, so the median reads as zero.

## Try it in one command

Requires Go 1.26+. No API key needed.

```sh
go run . demo
```

Open <http://localhost:8080/>. The demo starts the engine, feeds a simulated market to the user `demo` through the same path live ticks take, and keeps the chaos lab running so the audit is always on screen. Create a rule in the builder and watch it fire.

The demo picks its mode on start and logs it on the first line. With `TD_API_KEY` set, it checks the key against the REST API and the price WebSocket (8 s at most); if both accept it, the live stream and daily rules are on too (`demo mode: LIVE`). Without a key, or if the key is refused or the API is unreachable, it runs offline on the simulated market (`demo mode: OFFLINE`). `go run . demo --offline` (or `DEMO_OFFLINE=1`) never calls the API. The key is only read from the environment and sent in headers; it is never logged.

The script for a live demo, with a fallback plan and a checklist, is in [`GUION-DEMO.md`](GUION-DEMO.md) (Spanish, with the English lines to say). Screenshots, a recorded walkthrough and a recorded chaos run are in [`demo/capturas/`](demo/capturas/).

Other run modes:

```sh
TD_API_KEY=... go run . serve          # the real thing: WebSocket stream + daily rules
go run . chaos --seed 7 --kills 10     # the chaos lab from the terminal; exits non-zero on any violation
go test ./...                          # includes the organisers' public cases and 4 chaos runs
```

Settings are environment variables, listed in [`env.example`](env.example). State lives in one file, `$DATA_DIR/journal.jsonl`.

## Levels

| # | Level | Status | Evidence |
|---|---|---|---|
| 1 | Daily data | done | All 13 public daily cases pass in `go test` against the organisers' fixture file (`app/daily/daily_test.go`). Against the real API with the public `demo` key, `run_evals.py` passes the 6 daily cases that key can read (AAPL, BTC/USD, EUR/USD); the other 7 need symbols the `demo` key refuses |
| 2 | Stream | done, **not yet run against the real WebSocket** | Tested end to end against a local WebSocket server that speaks the same protocol (`TestLiveStreamOverWebSocket`). The public `demo` key is refused by the real WebSocket, so the first run with a real key is still pending |
| 3 | Restart | done | `TestRestartKeepsEverythingAndRepeatsNothing`, `TestRestartRemembersWhichLiveRulesFired`, and every chaos run kills the engine several times |
| 4 | Indicators on the stream | done | sma, ema, rsi, macd, bbands, roc, incremental, warmed up from `/time_series`. Checked against the oracle in every chaos run. `TestIndicatorsMatchTheAPI` compares all six with the API's own endpoints on the same candles: worst difference 0.0004% (limit 0.5%), EUR/USD, 30 candles each |
| 5 | Stream at scale | done | Rules are indexed by symbol; see the benchmark below |
| 6 | Fundamentals | done | The 3 public fundamentals cases pass in `go test` (`field` with array index, field vs field, missing path); F02 also passes against the real API with the `demo` key |
| 7 | Thousands of instruments under load | partly | Credit budget per minute, wait-for-next-minute on 429, one fetch per symbol per day shared by all users. Not load-tested against the real API |
| 8 | News and earnings | earnings only | Earnings work through `field`. News rules are not implemented |
| 9 | UI | done | Rule builder, active rules with backtest, live alert feed, chaos lab |

The organisers' `run_evals.py` passes validation (8/8) and CRUD (5/5) against a local instance. Its stream and restart sections need a real API key.

## How it works

### How rules are found for a tick

Rules are attached to the symbols they name. Each symbol has its own state: last price, candle series, and the list of rules bound to it. Symbols are hashed onto N shards; a shard is one goroutine and the only one that touches its symbols, so evaluation takes no locks and ticks of a symbol are processed in order.

A tick does three things, in `shard.process` (`app/stream/shard.go`):

1. updates the candle series of its symbol (a candle closes when the first tick of a later interval arrives, which updates the indicators that depend on it);
2. evaluates the rules bound to that symbol, and only those;
3. on a change of truth, records a firing or a re-arm.

The cost of a tick depends on the rules of its symbol, not on how many rules, users or symbols exist. A symbol that loses its last rule is unsubscribed and its state freed. Indicator instances are shared: 500 users with `rsi(5min, 14)` on EUR/USD share one RSI.

`POST /eval/ticks` and the WebSocket both end in that same function. The eval endpoint only adds what it needs on top: validation of the whole request before applying any of it, and a journal record.

### How duplicate alerts are prevented

- **A rule fires on a change, not on a state.** Each rule keeps, per symbol, whether its condition was true on the last evaluation. It fires when that goes from false to true, and can fire again only after it was false.
- **That state is durable.** The journal is an append-only file of JSON lines. A firing is one line, written with one `write(2)` before the alert is visible through the API, so it survives `kill -9`. A torn last line (the process died mid-write) is dropped on start. `fsync` runs every 200 ms to bound the loss on a power cut.
- **Live symbols** restore whether each rule had already fired from the last fire/re-arm record, so an always-true rule stays silent after a restart.
- **Eval symbols** are restored by replaying their ticks, in their original order relative to rule changes, through the same engine. That rebuilds candles, indicators and crossings exactly. Alert IDs are derived from (rule, symbol, tick time), so a replayed firing is recognised and not stored twice, and an alert that was lost because the process died between a tick and its alert is recorded on restart.
- **Daily rules** store the last candle they evaluated per symbol, and daily alert IDs are checked before recording.
- **Eval requests are all or nothing.** A request with one out-of-order tick is refused whole, so a client retry cannot half-apply.

### How credits are spent

Every REST call goes through one budget (`TD_CREDITS_PER_MIN`, default 610) that counts per wall-clock minute, like the API does. When the minute is spent, callers wait for the next one. On a `429` the rest of the minute is marked as spent and the call waits too; it is never retried right away.

| Call | When | Cost |
|---|---|---|
| `/time_series` 1day | Once per symbol per trading day, shared by every rule and user of that symbol | 1 |
| Indicator endpoint, 1day | Once per (symbol, indicator, parameters) per trading day, shared | 1 |
| Fundamentals endpoint | Once per (symbol, endpoint) every 12 hours, shared; a symbol the API has no such data for is remembered too, a transient failure is not | 1 |
| Any call the API refuses (unknown symbol, not in the plan) | Remembered for 10 minutes instead of asked again on every pass | 1 |
| `/time_series` intraday | Once when a stream rule first needs an indicator on a (symbol, interval) | 1 |
| Stream prices | WebSocket | 0 |

Daily data is cached until the next daily candle can close (00:00 UTC for forex and crypto, the evening of the exchange for stocks), so the cost of daily rules grows with the number of distinct symbols, not with users or rules. Concurrent requests for the same data share one call.

## Rules

```json
{
  "name": "EUR/USD above 1.085 with low RSI",
  "symbols": ["EUR/USD"],
  "condition": {"all": [
    {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1.085}},
    {"left": {"indicator": {"name": "rsi", "interval": "5min", "time_period": 14}}, "op": "lt", "right": {"value": 40}}
  ]}
}
```

The full schema is served at `GET /openapi.json`. Decisions the task left open:

- **Clock of a rule.** A rule with a `1day` indicator or a `field` is a daily rule, evaluated on each closed daily candle. Any other rule is a stream rule. Mixing stream intervals with `1day` indicators or fields is refused with `400` and a reason: one rule, one clock.
- **Backtest** takes rules made of price, `1day` indicators and fields. The candle before the window sets the starting state, so a condition that was already true when the window opens does not fire on its first day.
- **Indicators.** On stream intervals (`1min` to `4h`) the engine computes sma, ema, rsi, roc, macd and bbands from its own candles; other names are refused. On `1day` any API indicator is accepted and its parameters are passed through; values come from the API's indicator endpoints, so they are the API's numbers.
- **A new rule** is judged from its first tick: if the condition is already true it fires once. A crossing needs a previous value seen by that rule.
- **Missing values** (indicator warming up, field absent for the symbol) make the comparison false.
- **Errors** always look like `{"error": "condition.all[1].left.indicator.interval: unsupported interval \"13min\"; supported: ..."}`: the JSON path, then what to fix.

## Benchmark

`go test ./app/stream -bench . -benchtime 2s`, on a laptop CPU (Intel Core Ultra 7 155H), one shard, rules of the form `price crosses_above X AND rsi(1min, 14) < 70`:

| Scenario | Per tick | Notes |
|---|---|---|
| 20,000 rules over 2,000 symbols, 500 users | 1.7 µs | 10 rules per symbol; about 600,000 ticks/s on one core, 0.5 alerts per tick |
| 1,000 rules on one symbol | 73 µs | Worst case for a single symbol; 24.5 alerts per tick |

Thresholds sit inside the price range on purpose, so half the ticks fire something: the figures include building the alerts. The run was taken on an idle machine; under load from other processes the same benchmark measured 13.9 µs and 391 µs.

## Code layout

```
main.go            no logic
cmd/               run modes as cobra commands: serve, demo, chaos
app/app.go         wiring, restart order, routes
app/rule/          condition language, validation, CRUD   (controller, service)
app/stream/        tick-to-alert path, eval ticks, feed   (controller, service, worker, engine)
app/daily/         backtest, daily rules, data cache      (controller, service, worker)
app/alert/         alert identity and storage             (controller, service)
app/market/        candles and incremental indicators, no I/O
app/twelvedata/    REST client with the credit budget, WebSocket client
app/journal/       the append-only file
app/lab/           chaos lab and oracle
app/web/           UI and openapi.json, embedded
```

Adding an operand is one entry in `operands` (`app/rule/operand.go`), an operator one entry in `operators` (`app/rule/operator.go`), a stream indicator one entry in `streamIndicators` (`app/market/indicator.go`).

## Deploy

The binary is the whole deployment: UI and API description are embedded.

```sh
docker build -t alert-engine .
docker run -p 8080:8080 -e TD_API_KEY=... -v alert-data:/data alert-engine
```

[`render.yaml`](render.yaml) describes a free Render web service built from the Dockerfile. Run a single instance: state is one local file. On a free instance without a persistent disk the journal survives a process restart inside the container but not a redeploy.

## Not done

- The real WebSocket has not been exercised: the public `demo` key is rejected with `401`, and no other key was available. The client follows the documented protocol and is tested against a local server.
- News rules (part of level 8).
- `go test -race` and `golangci-lint` were not run: the machine this was built on has no C compiler.
- The Docker image was not built locally.
