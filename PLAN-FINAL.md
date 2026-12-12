# Final plan

Plan for finishing the alert engine against the official task, [twelvedata/hackathon-backend](https://github.com/twelvedata/hackathon-backend) (read at commit `2e38231`, 2026-12-12). It records what the task asks, what was decided and why, and what is left.

## What the task rewards

1. **Levels that fully pass.** A level counts only if every hidden check of that level passes; "partly works" scores zero. Level 1 or 2 is mandatory.
2. **Exactness.** Alerts are compared against a reference on the same ticks: misses, extras, duplicates, latency. `kill -9` is done live at the demo.
3. **Code that is easy to extend.** A new operand, operator or data source goes in one place. Stated house style: domain packages with controller/service/repository/worker, `main.go` without logic, cobra commands, `gin.New()` with an explicit middleware chain, `log/slog`, standard library before dependencies, tests with `testing` only.
4. **An API that AI agents can use.** Consistent JSON, `400` reasons that say what to fix, a machine-readable description.

So the plan optimises for correctness that can be demonstrated, before breadth.

## Starting point

The repository held an engine written before the task was published: flat rules (`price_above`, `pct_move`), one global rule list, standard library only, a REST polling feed. None of its API matched the task. It was replaced, keeping its good ideas: shards that own their symbols, backpressure instead of drops, deterministic alert IDs.

## Decisions

| Question | Decision | Why |
|---|---|---|
| Dependencies | gin, cobra, coder/websocket; everything else standard library | The task names gin and cobra as house style. A WebSocket client is not worth hand-writing |
| Persistence | One append-only JSON-lines journal, one `write(2)` per record, background `fsync` | `kill -9` cannot lose a completed write. No database to operate or to mock. The file is readable with a text editor during a demo |
| Restart of eval symbols | Journal the eval ticks and replay them through the same engine | The task requires eval state to survive a restart and forbids a separate code path. Replay rebuilds candles, indicators and crossings exactly, with no serialisation code per indicator |
| Restart of live symbols | Journal only fire / re-arm per rule and symbol; re-warm indicators from `/time_series` | Live ticks are unbounded and cannot be replayed. Whether a rule already fired is the only thing that prevents a repeat |
| Alert identity | Hash of (rule, symbol, tick time, repeat number) | Makes replay idempotent. The repeat number exists because two ticks can carry the same timestamp; the chaos lab found that case |
| Concurrency | Symbols hashed onto shards; a shard is one goroutine that owns its symbols | No locks on the hot path, per-symbol order for free, and "a tick checks only the rules of its symbol" by construction |
| Ordering of rule changes and eval ticks | One mutex shared by rule create/delete and eval requests | Journal order must equal the order things happened, or replay could apply a tick to a rule that did not exist yet |
| Condition language | Compiled tree; operands and operators are registry entries; operands read a `Snapshot` interface | The stream engine, the daily evaluator and tests provide three snapshots for one evaluator. Adding an operand does not touch them |
| Evaluation of groups | Every comparison is evaluated on every tick, no short-circuit | A crossing needs the previous operands even while a sibling branch is false |
| Daily indicators | Fetched from the API's indicator endpoints, cached | The expected results are built from the API's own values; any API indicator works without implementing it |
| Stream indicators | sma, ema, rsi, roc, macd, bbands, incremental, O(period) memory, TA-Lib seeding | The six the task lists. Seeding conventions decide whether values match the API within 0.5% |
| Late rules on eval symbols | Keep a 1-minute candle log per eval symbol and derive any interval from it | A rule created after ticks were sent must see the same candles as one created before. All stream intervals are multiples of a minute |
| Mixed rules (stream interval with `1day` or `field`) | `400` with a reason | The task leaves it open and penalises silent wrong results. One rule, one clock is easy to explain |
| Backtest first day | The candle before the window sets the starting state | A condition already true when the window opens did not "become true" in it |
| New daily rule | Judged on the latest closed candle; fires once if already true | Same behaviour as a stream rule on its first tick |
| Closed daily candle | Forex and crypto: before 00:00 UTC today. Exchanges: today counts after 18:00 exchange time | Counting an open candle would fire on a price that is not final. The task defines the forex/crypto boundary; the exchange one is conservative |
| Credits | One budget per wall-clock minute; wait for the next minute on exhaustion and on `429`; daily data cached until the next close; in-flight requests shared | Level 7 text, literally. Cost grows with distinct symbols, not with users |
| Time format | RFC 3339 UTC with exactly three fractional digits | Some RFC 3339 parsers, including the one in the eval script on Python 3.8 to 3.10, reject fractions that are not 3 or 6 digits |

## The differentiator: a chaos lab with an oracle

Every engine in this hackathon will claim "exactly once". This one shows it.

- `app/lab/oracle.go` is a second implementation of the task's semantics, written to be obviously correct rather than fast: it keeps every tick, rebuilds candles from them, recomputes indicators from the full history with textbook formulas, and interprets the rule JSON directly. It imports nothing from the rule compiler, the candle builder or the indicators.
- `app/lab/chaos.go` replays a seeded random market into a real engine (same services the HTTP controllers call, real journal on disk) and injects: `kill -9` with and without a torn journal write, retried requests, requests with a tick in the past, concurrent requests, rules created and deleted mid-stream.
- After every few batches the lab compares every stored alert with the oracle: lost, duplicated, extra, plus requests that were wrongly accepted or refused.
- It runs three ways: `go test` (four seeds), `go run . chaos` (exit code for CI), and live in the UI.

It paid for itself on its first run, where it reported 3 lost alerts out of 7,003: two firings of one rule on ticks with the same timestamp shared an alert ID, and one was dropped on restart.

## Build order

1. Market primitives: intervals, candle builder, indicators. Pure, tested by hand-computed values.
2. Rule language: parser with path-precise errors, registries, evaluation semantics.
3. Journal and alert store.
4. Stream engine, eval endpoint, restart.
5. Twelve Data client: budget, `429`, WebSocket with reconnect and resubscribe.
6. Daily: data cache, backtest, worker, fundamentals.
7. Chaos lab and oracle.
8. HTTP surface: gin, OpenAPI, stats, UI.
9. Tests against the organisers' public cases; benchmark; docs; Docker.

## Verification

| What | How |
|---|---|
| Public daily and fundamentals cases (16) | `go test ./app/daily`, on the organisers' fixture file served by a fake API that also returns today's open candle |
| Public validation cases (8) and CRUD (5) | `go test ./app` and the organisers' `run_evals.py` against a local instance |
| Eval ticks: exact firing, all-or-nothing, order across restarts | `go test ./app` |
| Restart: rules kept, nothing repeated, eval state continues, live rules remember | `go test ./app`, every chaos run |
| WebSocket: subscribe, fire, warm-up, reconnect, resubscribe | `go test ./app` against a local WebSocket server |
| Indicators against the API | `TD_LIVE=1 go test ./app/twelvedata -run MatchTheAPI -v` |
| Credit budget and `429` | `go test ./app/twelvedata` with a fake clock |
| Scale | `go test ./app/stream -bench .` |

## Left to do

- Run against the real WebSocket with a real key, then `run_evals.py --only stream` and the restart check. The public `demo` key is refused by the WebSocket.
- Deploy to a public HTTPS URL. `render.yaml` is ready; creating the account and setting the key is a manual step.
- News rules (level 8).
- `go test -race` and `golangci-lint` on a machine with a C compiler.
- Level 7 under real load: the budget and the cache are in place, but thousands of instruments were not run against the real API.
