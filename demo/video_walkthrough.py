"""Rehearses GUION-VIDEO.md shot by shot against a running demo.

    bin/alert-engine.exe demo --offline --addr :8090
    python demo/video_walkthrough.py http://localhost:8090/

Saves one screenshot per shot, a recorded walkthrough and the measured time of
each shot in demo/capturas/video/. The pauses are the time each line takes to
say, so the total is what the video will last.
"""

import json
import sys
import time
from pathlib import Path

from playwright.sync_api import sync_playwright

URL = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8080/"
OUT = Path(__file__).resolve().parent / "capturas" / "video"
OUT.mkdir(parents=True, exist_ok=True)

timings = []


def shot(page, n, name, hold):
    """Wait `hold` seconds of narration, then capture the shot as it ends."""
    page.wait_for_timeout(int(hold * 1000))
    page.screenshot(path=str(OUT / f"{n:02d}-{name}.png"))


with sync_playwright() as p:
    browser = p.chromium.launch()
    ctx = browser.new_context(viewport={"width": 1600, "height": 900},
                              record_video_dir=str(OUT), record_video_size={"width": 1600, "height": 900})
    page = ctx.new_page()
    page.goto(URL)
    page.wait_for_selector(".alert")
    # The demo loop runs the lab every few seconds; start the take while it is idle,
    # as the script tells Ander to do.
    page.wait_for_function("document.querySelector('#l-verdict').textContent.includes('running')", timeout=30000)
    page.wait_for_function("document.querySelector('#l-verdict').textContent.startsWith('clean')", timeout=30000)
    t0 = time.monotonic()

    def mark(n, name, start):
        timings.append({"shot": n, "name": name, "seconds": round(time.monotonic() - start, 1)})

    # 1. Hook: the whole dashboard.
    s = time.monotonic(); shot(page, 1, "hook", 9); mark(1, "hook", s)

    # 2. Live market: ticks, alerts and the feed moving.
    s = time.monotonic(); shot(page, 2, "motor-en-marcha", 9); mark(2, "engine running", s)

    # 3. A rule in four clicks.
    s = time.monotonic()
    page.locator("#new-h").scroll_into_view_if_needed()
    page.get_by_role("button", name="Price crosses level").click()
    page.wait_for_timeout(1200)
    page.locator("#picks").get_by_role("button", name="EVAL:BTC/USD", exact=True).click()
    page.wait_for_timeout(1200)
    page.locator("#builder input.numin").first.fill("50000")
    page.wait_for_timeout(1500)
    page.screenshot(path=str(OUT / "03-regla-escrita.png"))
    page.locator("#create").click()
    page.wait_for_selector("#createmsg.ok")
    shot(page, 4, "regla-creada", 3)
    mark(3, "create rule", s)

    # 4. It fires: the new rule's alerts land in the feed.
    s = time.monotonic()
    page.wait_for_function(
        "[...document.querySelectorAll('#feed .rn')].some(e => e.textContent.includes('above 50000'))", timeout=60000)
    shot(page, 5, "regla-disparada", 4)
    mark(4, "rule fires", s)

    # 5. Chaos lab: press Run chaos, the engine is killed eight times on screen.
    s = time.monotonic()
    page.evaluate("window.scrollTo({top: 0, behavior: 'smooth'})")
    page.wait_for_timeout(1500)
    page.locator("#r-go").click()
    ours = "document.querySelector('#l-cfg').textContent.startsWith('seed 7,')"
    page.wait_for_function(ours + " && document.querySelector('#l-verdict').textContent.includes('running')", timeout=60000)
    waited = round(time.monotonic() - s, 1)
    page.wait_for_function("document.querySelectorAll('#l-events li').length >= 3", timeout=30000)
    page.screenshot(path=str(OUT / "06-chaos-kills.png"))
    page.wait_for_function(ours + " && document.querySelector('#l-verdict').textContent.startsWith('clean')", timeout=60000)
    mark(5, "chaos run (incl. %.1f s waiting for the lab)" % waited, s)

    # 6. The verdict: lost / duplicated / extra at zero.
    s = time.monotonic(); shot(page, 7, "veredicto", 10); mark(6, "verdict", s)

    # 7. Close.
    s = time.monotonic(); shot(page, 8, "cierre", 8); mark(7, "close", s)

    total = round(time.monotonic() - t0, 1)
    lab = page.evaluate("fetch('/lab').then(r => r.json())")
    video = page.video.path()
    ctx.close()
    browser.close()

Path(video).replace(OUT / "recorrido-video.webm")
report = {"total_seconds": total, "shots": timings,
          "chaos": {k: lab.get(k) for k in ("config", "kills", "torn_writes", "alerts_expected", "alerts_got",
                                            "lost", "duplicated", "extra", "elapsed_ms", "verdict")}}
(OUT / "tiempos.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
print(json.dumps(report, indent=2))
