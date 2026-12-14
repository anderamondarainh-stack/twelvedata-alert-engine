# Video script (about 87 s, 2 min at most)

Recorded demo of the alert engine for the Twelve Data organisers. Offline mode: no API key, no network, same result every take.

## Before you hit record

1. In the repo root: `go run . demo --offline` (or `bin\alert-engine.exe demo --offline`). Wait for `demo mode: OFFLINE (forced)` in the log.
2. Chrome on <http://localhost:8080/>, window about 1600 × 900, zoom 90 % if the counters do not fit. Close other tabs and notifications. No terminal or `.env` on screen.
3. Start recording when the Chaos Lab badge says **CLEAN: 0 VIOLATIONS** (not RUNNING).

Reference screenshots for every shot are in [`demo/capturas/video/`](demo/capturas/video/), with a full recorded rehearsal (`recorrido-video.webm`) and the measured times (`tiempos.json`). `python demo/video_walkthrough.py http://localhost:8080/` replays the whole script against a running demo.

## Shots

| # | Time | On screen | Do | Say |
|---|---|---|---|---|
| 1 | 0:00-0:12 (12 s) | Top of the page: status strip, Chaos Lab, feed on the right. [01-hook.png](demo/capturas/video/01-hook.png) | Nothing. Let the numbers move. | "This is an alert engine for Twelve Data, written in Go. Traders write rules, the engine watches the market, and every alert is stored exactly once. Even if the process is killed mid-write." |
| 2 | 0:12-0:20 (8 s) | Status strip and **Fired alerts**. [02-motor-en-marcha.png](demo/capturas/video/02-motor-en-marcha.png) | Move the mouse over *Ticks processed*, then down the feed. | "Four rules are running on a simulated market, through the same path live ticks take. Alerts land here, on the right." |
| 3 | 0:20-0:34 (14 s) | **New rule**. [03-regla-escrita.png](demo/capturas/video/03-regla-escrita.png), [04-regla-creada.png](demo/capturas/video/04-regla-creada.png) | Scroll down. Click **Price crosses level**, then **EVAL:BTC/USD**, type `50000` in the empty box, click **Create rule**. | "Let's add one. Price crosses a level. Bitcoin. Fifty thousand. Create. It's live straight away." |
| 4 | 0:34-0:42 (8 s) | The new rule on top of **Active rules**, its alerts in the feed. [05-regla-disparada.png](demo/capturas/video/05-regla-disparada.png) | Point at the first alert named *price crosses above 50000*. | "And it's firing. It fires on the change, not on the state, so it never repeats itself." |
| 5 | 0:42-0:47 (5 s) | Back to the top. | Scroll up to **Chaos Lab**. | "Now the part that matters. What happens when things break?" |
| 6 | 0:47-1:05 (18 s) | Chaos Lab running: red flash on every kill, `KILL 1…8` in the event log, counters stuck at 0. [06-chaos-kills.png](demo/capturas/video/06-chaos-kills.png) | Leave Seed 7, Kills 8, Ticks 240000. Click **Run chaos**. The run takes about 12 s, plus up to 5 s if the demo's own run is still going. | "I replay a quarter of a million ticks into a real engine, and the lab kills it eight times. It tears the journal mid-write, retries and reorders requests. Every red flash is a kill." |
| 7 | 1:05-1:17 (12 s) | Badge **CLEAN: 0 VIOLATIONS**, `AUDIT` line, *expected = stored*. [07-veredicto.png](demo/capturas/video/07-veredicto.png) | Point at the three zeros, then at the two big numbers on the right. | "An independent oracle, sharing no code with the engine, says which alerts must exist. Over twenty thousand expected, the same number stored. Lost zero. Duplicated zero. Extra zero." |
| 8 | 1:17-1:27 (10 s) | Same view. [08-cierre.png](demo/capturas/video/08-cierre.png) | Nothing. Stop recording after the last word. | "The same lab runs from the terminal and in go test, and it fails on a single violation. Code and README are on GitHub. Thanks!" |

Total: about 87 s. With pauses and a retake of one line it stays under 2 minutes.

## If something goes off script

| What you see | What to do |
|---|---|
| After **Run chaos** the message says *Another run is in progress; yours starts as soon as it ends…* | Keep talking: the demo's own run ends in about 3 s and yours starts by itself. In the final rehearsal it waited 4.5 s. You know it's yours when the line under the progress bar says `seed 7`. |
| The new rule hasn't fired after 8 s | The simulated price wanders around 50 000; say shot 4's line once it shows, or cut that wait in editing. |
| The badge switches to RUNNING after your run | It won't for 45 s: after a manual run the demo's own loop waits so your result stays on screen. |
| Anything else | Ctrl+C, start again with `go run . demo --offline` (clean state in 3 s), reload the page. |

## Measured in the rehearsal (13 Dec 2026)

Playwright run of shots 1-8 against `bin/alert-engine.exe demo --offline`, 1600 × 900. Times of the clicks and holds; the narration above is timed to cover them.

| Shot | Measured |
|---|---|
| 1 hook | 9.1 s hold |
| 2 engine running | 9.1 s hold |
| 3 create rule | 7.2 s (four clicks and the create) |
| 4 rule fires | 4.1 s |
| 5-6 chaos run | 16.9 s, of which 4.5 s waiting for the demo's own run; the run itself 12.3 s |
| 7 verdict | 10.1 s hold |
| 8 close | 8.1 s hold |

Chaos result in that take: seed 7, 240 000 ticks, 8 kills (4 with a torn journal write), 21 066 alerts expected and 21 066 stored, lost 0, duplicated 0, extra 0. Two takes gave the same 21 066: the seed fixes the market. Clicks and holds added up to 64.4 s.
