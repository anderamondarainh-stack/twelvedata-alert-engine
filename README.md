# tdalert: real-time price alert engine in Go

A small, dependency-free (stdlib only) alert engine built for the Twelve Data Hackathon (backend track, December 2026). Users subscribe to price signals; the engine evaluates every tick against them and delivers each alert **fast, once and correctly**.

> Status: working engine with unit tests, an HTTP API, SSE live stream, metrics and a load generator. It was written before the official task spec was published and has not been adapted to the `twelvedata/hackathon-backend` eval harness.

## Design

- **Sharded, lock-free evaluation.** Symbols are hashed onto N shards. Each shard is a single goroutine that owns its symbols' state and rules, so evaluation takes no locks and per-symbol tick order is preserved.
- **Backpressure, not drops.** Ingest blocks when a shard queue is full instead of silently discarding ticks: the dropped tick could be exactly the one that crosses a threshold.
- **Fire once.** Rules fire on a false-to-true transition (`cross`, the default) with an optional hysteresis band before re-arming, so a price oscillating around a threshold does not spam alerts. `once: true` deletes the rule after its first alert.
- **Idempotent delivery.** Alert IDs are deterministic (rule ID + fire number), so they double as idempotency keys: webhook retries never create duplicates downstream.
- **Out-of-order and duplicate ticks.** An optional per-symbol `seq` from the feed lets the engine discard stale or repeated ticks.
- **Latency measured end to end**, from the moment a tick is read off the wire to the moment the alert fires (`latency_ms` on every alert, percentiles on `/metrics`).

## Rules

```json
{
  "id": "aapl-200",
  "symbol": "AAPL",
  "condition": "price_above",
  "threshold": 200,
  "trigger": "cross",
  "hysteresis_pct": 0.5,
  "once": false
}
```

| Field | Values |
|---|---|
| `condition` | `price_above`, `price_below`, `pct_move` (absolute % change over `window_sec`) |
| `trigger` | `cross` (default: only on a false-to-true transition) or `level` (also fires if already true on the first tick) |
| `hysteresis_pct` | re-arm band in percent of the threshold, `[0, 100)` |
| `id` | optional, `[A-Za-z0-9_-]{1,64}`; IDs are never reused |

## HTTP API

| Method & path | Description |
|---|---|
| `GET /healthz` | liveness |
| `GET /rules` | list rules |
| `POST /rules` | create a rule (requires `Authorization: Bearer $API_TOKEN` if set) |
| `DELETE /rules/{id}` | delete a rule (same auth) |
| `GET /alerts` | recent alerts |
| `GET /events` | live alerts as Server-Sent Events |
| `GET /metrics` | throughput, queue depth and latency percentiles |
| `POST /ingest` | push ticks (JSON or NDJSON); only mounted when `INGEST_TOKEN` is set or `FEED=http` |
| `GET /` | minimal web UI |

## Run

Requires Go 1.22+.

```sh
go build ./... && go vet ./... && go test ./...

# synthetic feed, no API key needed
FEED=synthetic PORT=8080 go run ./cmd/engine

# create a rule and watch alerts
curl -X POST localhost:8080/rules -d '{"symbol":"AAPL","condition":"price_above","threshold":190}'
curl -N localhost:8080/events
```

Feeds (`FEED`): `synthetic` (built-in random walk), `twelvedata_rest` (polls the Twelve Data REST API with `TD_API_KEY`, rate-limited by `TD_CREDITS_PER_MIN`) or `http` (wait for `POST /ingest`). See `env.example` for every setting.

### Load test

```sh
FEED=http go run ./cmd/engine
go run ./cmd/loadgen -url http://localhost:8080/ingest -rate 20000 -dur 30s
```

### Docker

```sh
docker build -t tdalert .
docker run -p 8080:8080 -e FEED=synthetic tdalert
```

State lives in memory, so run a single instance.

## Layout

```
cmd/engine      main binary
cmd/loadgen     tick load generator
internal/engine sharded rule evaluation
internal/feed   synthetic, Twelve Data REST and HTTP ingest feeds
internal/notify alert dispatcher, SSE broker, webhook sender
internal/api    HTTP routes and embedded web UI
internal/metrics counters and latency histograms
internal/model  shared types
```
