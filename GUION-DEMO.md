# Guion de la demo en vivo (4 minutos)

Demo del motor de alertas para la organización del hackathon de Twelve Data. Las frases a decir van en inglés; las instrucciones, en español.

## Arranque: un comando

Desde la raíz del repo (Go 1.26 o superior):

```sh
go run . demo
```

Abre <http://localhost:8080/>. En la primera línea del log se ve en qué modo ha arrancado:

| Línea del log | Qué significa |
|---|---|
| `demo mode: LIVE (Twelve Data key accepted)` | `TD_API_KEY` está puesta y la aceptan tanto la REST como el WebSocket. Stream real y reglas diarias activos, además del mercado simulado y el chaos lab |
| `demo mode: OFFLINE (TD_API_KEY not set)` | No hay key. Mercado simulado y chaos lab, sin red |
| `demo mode: OFFLINE (Twelve Data key refused or API unreachable)` | Había key, pero la API la ha rechazado o no ha respondido en 8 s. Arranca en offline sin más; la demo no se cae |
| `demo mode: OFFLINE (forced)` | Arrancado con `--offline` o `DEMO_OFFLINE=1`. No hace ninguna llamada a Twelve Data |

La key se lee solo de la variable de entorno `TD_API_KEY` y viaja en cabeceras: no aparece en el log ni en ninguna URL. No va en el repo.

```powershell
# PowerShell: con key (sin pegarla en pantalla compartida)
$env:TD_API_KEY = (Get-Clipboard); go run . demo
# PowerShell: offline a la fuerza, pase lo que pase con la red
go run . demo --offline
```

```sh
# bash
TD_API_KEY=... go run . demo
DEMO_OFFLINE=1 go run . demo
```

**Recomendación:** la demo entera funciona en offline y es el camino seguro. El stream real de Twelve Data no se ha probado nunca con una key de verdad (la pública `demo` la rechaza el WebSocket). Usa LIVE solo si el día antes has visto `demo mode: LIVE` y una regla sobre `BTC/USD` disparando.

Si el 8080 está ocupado: `go run . demo --addr :8081` y abre <http://localhost:8081/>.

## Recorrido (4 min)

Antes de compartir pantalla: el navegador en <http://localhost:8080/> con zoom al 90 %, y una terminal en la raíz del repo al lado.

### 0:00-0:30 · El problema

Señala la página sin tocar nada.

> "This is an alert engine for Twelve Data, written in Go. Traders describe market events as rules, the engine watches the market and records every alert **exactly once**, even if the process is killed with kill -9 in the middle of a write."
>
> "The interesting part is not the happy path. It's proving that no alert is lost or duplicated when things break. So the engine ships with its own adversary."

### 0:30-1:30 · Motor en marcha y una regla en vivo

Señala la barra de estado (Ticks processed, latencia, Rules, Alerts) y la columna **Fired alerts** de la derecha, que ya se está llenando con las 4 reglas del usuario `demo`.

> "The user `demo` has four rules running on a simulated market that goes through exactly the same path live WebSocket ticks take."

Crea una regla en directo, en **New rule**:
1. **Start from** → `Price crosses level`.
2. En los símbolos rápidos, pulsa `EVAL:BTC/USD`.
3. En la caja numérica de la condición escribe `50000`.
4. **Create rule**. Aparece en **Active rules** y, en pocos segundos, sus alertas en **Fired alerts**.

> "A rule fires on a change, not on a state: when the condition goes from false to true. It can fire again only after it was false. That state is written to an append-only journal before the alert is visible, so a restart can't repeat it."

Si da tiempo, abre el desplegable **JSON request body**:

> "Everything on this page is the public HTTP API. An agent can do the same with this JSON body."

### 1:30-2:45 · Chaos Lab (lo que hay que recordar)

Baja a **Chaos Lab**. Deja `Seed 7`, `Kills 8`, `Ticks 240000` y pulsa **Run chaos**. Tarda unos 11 s: cada kill hace un destello rojo y aparece como `KILL n` en el registro bajo la barra de progreso. El demo tiene el lab corriendo en bucle, así que puede que ya veas un veredicto al abrir la página; si pulsas mientras otra pasada está en curso, el botón dice *Another run is in progress; yours starts as soon as it ends…* y lanza la tuya al acabar (2-3 s). Sabrás que es la tuya porque abajo pone `seed 7`.

> "The chaos lab replays a seeded market into a real engine while we kill it, tear its journal mid-write, retry, reorder and send requests concurrently, and add and delete rules mid-run."
>
> "An independent oracle, a slow textbook implementation that shares no code with the engine, says which alerts must exist."

Cuando termine, señala los tres contadores a **0** y la igualdad *expected = stored*:

> "Lost zero, duplicated zero, extra zero. Over twenty thousand alerts expected by the oracle, the same number stored by the engine, after eight kills."

### 2:45-3:30 · Lo mismo desde la terminal

```sh
go run . chaos --seed 3
```

Tarda unos 10 s (6 kills) y termina en `verdict clean` con `lost=0  duplicated=0  extra=0`. Mientras corre, los `engine restored` del log son los reinicios tras cada kill.

> "Every 'engine restored' line is the engine coming back after a kill. Same lab from the command line. It exits non-zero on a single violation, so it runs in CI. Four seeds of it are part of `go test`."

### 3:30-4:00 · Cómo está hecho y cierre

> "Three design choices. Rules are indexed by symbol and each symbol lives on one shard goroutine, so a tick only costs the rules of its symbol: about 1.7 microseconds per tick with twenty thousand rules. Alert IDs are derived from rule, symbol and tick time, so a replay after a crash recognises what it already stored. And every REST call goes through one credit budget: daily data is fetched once per symbol per day and shared by every user."
>
> "To be transparent: the real WebSocket hasn't been exercised yet because the public demo key is refused there. It's tested against a local server that speaks the same protocol. The repo README lists every level and its evidence. Thank you!"

## Preguntas probables

| Pregunta | Respuesta |
|---|---|
| *What happens on a power cut, not just kill -9?* | "Each alert is one write before it's visible, and fsync runs every 200 ms, so a power cut can lose at most the last 200 ms. A torn last line is dropped on start." |
| *How does it scale to thousands of users?* | "Cost per tick depends on the rules of that symbol, not on the total. Indicators are shared: 500 users with the same RSI share one instance." |
| *How do you avoid burning API credits?* | "One budget per minute for the whole engine. On a 429 it waits for the next minute instead of retrying. Daily data is cached until the next daily candle can close." |
| *Is the indicator math right?* | "A test compares our streaming SMA, EMA, RSI, MACD, Bollinger and ROC with Twelve Data's own endpoints on the same candles: worst difference 0.0004 %." |
| *What's missing?* | "News rules, and a run against the real WebSocket with a real key." |

## Plan B

| Si falla... | Haz esto |
|---|---|
| La red o la API de Twelve Data | Nada que hacer: el modo offline no usa red. Si arrancaste en LIVE y algo va raro, `Ctrl+C` y `go run . demo --offline` (estado limpio en 3 s) |
| `go run` (no compila, falta un módulo, sin red para descargar dependencias) | Usa el binario compilado la víspera: `bin\alert-engine.exe demo --offline` |
| El puerto 8080 | `--addr :8081` |
| El navegador o la pantalla compartida | Comparte el vídeo [`demo/capturas/demo-offline.webm`](demo/capturas/demo-offline.webm) (recorrido grabado de la UI) o las capturas `demo/capturas/0*.png` en orden (01 dashboard, 02-03 regla en vivo, 04 JSON, 05-07 chaos lab, 08 página completa) |
| La terminal en el paso 2:45 | Enseña la salida grabada en [`demo/capturas/chaos-terminal.txt`](demo/capturas/chaos-terminal.txt) |
| Todo el portátil | El vídeo y las capturas están en el repo público de GitHub, carpeta `demo/capturas/`; se pueden abrir desde otro ordenador |

## Checklist previa (la víspera y 30 min antes)

1. **La víspera, compila y llena la caché de módulos:** `go build -o bin/alert-engine.exe .` y `go test ./...` en verde. Así el día de la demo no hace falta red para compilar.
2. **Decide el modo:** si vas a usar LIVE, arranca con `TD_API_KEY` y confirma que el log dice `demo mode: LIVE` y que una regla sobre `BTC/USD` dispara. Si no lo ves claro, offline (`--offline`).
3. **30 min antes, ensayo en seco:** `go run . demo`, abre <http://localhost:8080/>, crea la regla de 50 000, lanza un **Run chaos** con seed 7 (8 kills, 240 000 ticks) y comprueba que acaba en 0 / 0 / 0. Para con `Ctrl+C` y vuelve a arrancar para empezar en limpio (el modo demo guarda el estado en una carpeta temporal que se borra al salir).
4. **Pantalla:** cierra pestañas, correos y notificaciones; navegador al 90 %; terminal con letra grande y en la raíz del repo; que no haya ninguna key ni `.env` a la vista.
5. **Plan B a mano:** el vídeo `demo/capturas/demo-offline.webm` y `chaos-terminal.txt` abiertos en una pestaña o carpeta, y el enlace al repo copiado.
