"""Records the GUION-VIDEO.md take at 1920x1080, timed to the narration.

    python demo/video/build/record.py [http://localhost:8080/]

Reads vo/<shot>.mp3 + vo/<shot>.words.json (word timings) and plays the script
against the running offline demo: every cursor move is scheduled so it lands on
the word that describes it. Writes frames/ (CDP screencast JPEGs with their
timestamps) and events.json (when each narration segment starts, camera moves).
assemble.py turns that into the MP4.
"""

import base64
import json
import shutil
import subprocess
import sys
import time
from pathlib import Path

from playwright.sync_api import sync_playwright

URL = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8080/"
HERE = Path(__file__).resolve().parent
FR = HERE / "frames"
VO = HERE / "vo"
shutil.rmtree(FR, ignore_errors=True)
FR.mkdir()

WORDS = {p.name.split(".")[0]: json.loads(p.read_text(encoding="utf-8")) for p in VO.glob("*.words.json")}


def dur(shot):
    out = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0",
                          str(VO / f"{shot}.mp3")], capture_output=True, text=True).stdout
    return float(out)


def w(shot, word, nth=0):
    """Start time (s) of a word in a shot's clip."""
    hits = [x for x in WORDS[shot] if x["w"].strip(".,!?").lower() == word.lower()]
    return hits[nth]["t"]


def gap_before(shot, word, nth=0):
    """A cut point in the silence just before `word`."""
    ws = WORDS[shot]
    i = [k for k, x in enumerate(ws) if x["w"].strip(".,!?").lower() == word.lower()][nth]
    return (ws[i - 1]["e"] + ws[i]["t"]) / 2


events = []
frames = []
TITLE_OPEN = """
<div class="k ln">TWELVE DATA HACKATHON &middot; BACKEND TRACK</div>
<div class="h ln">Alerts stored <b>exactly once</b>.<br>Even after kill -9.</div>
<div class="s ln">A real-time alert engine in Go, with its own chaos lab<br>and an independent oracle that audits every alert.</div>
<div class="t ln">Team &middot; Ander Amondarain <span>&nbsp;/&nbsp; Go &middot; Twelve Data API</span></div>
"""
TITLE_CLOSE = """
<div class="k ln">LOST 0 &middot; DUPLICATED 0 &middot; EXTRA 0</div>
<div class="h ln">Exactly-once alerts<br>for <b>Twelve Data</b>.</div>
<div class="s ln">github.com/anderamondarainh-stack/twelvedata-alert-engine<br><span style="color:#888">go run . demo &nbsp;&middot;&nbsp; go run . chaos &nbsp;&middot;&nbsp; go test ./...</span></div>
<div class="t ln">Built by Ander Amondarain <span>&nbsp;/&nbsp; Twelve Data Hackathon 2026</span></div>
"""

with sync_playwright() as p:
    browser = p.chromium.launch(args=["--hide-scrollbars", "--force-color-profile=srgb"])
    ctx = browser.new_context(viewport={"width": 1920, "height": 1080}, device_scale_factor=1)
    page = ctx.new_page()
    page.goto(URL)
    page.wait_for_selector(".alert")
    page.add_script_tag(path=str(HERE / "overlay.js"))

    def js(code, arg=None):
        return page.evaluate(code, arg)

    def hold(sec):
        page.wait_for_timeout(int(max(0, sec) * 1000))

    def until(t_abs):
        hold(t_abs - time.time())

    def waitf(expr, label, timeout=90000):
        try:
            page.wait_for_function(expr, timeout=timeout)
        except Exception:
            page.screenshot(path=str(HERE / f"fail-{label}.png"))
            print("FAILED waiting for", label, js("() => [document.querySelector('#l-verdict').textContent, document.querySelector('#l-cfg').textContent, document.querySelector('#createmsg') && document.querySelector('#createmsg').textContent]"))
            raise

    def cam(cx, cy, s, d):
        events.append({"t": time.time(), "type": "cam", "cx": cx, "cy": cy, "s": s, "dur": d})

    def move(target, d=0.8, fx=0.5, fy=0.5):
        js("([t,d,fx,fy]) => { __v.moveTo(t, d, fx, fy); }", [target, int(d * 1000), fx, fy])

    def movel(loc, d=0.8, fx=0.5, fy=0.5):
        b = loc.bounding_box()
        move([b["x"] + b["width"] * fx, b["y"] + b["height"] * fy], d)

    def click_here():
        x, y = js("__v.pos()")
        js("__v.press()")
        page.mouse.click(x, y)

    def seg(shot, a, b, actions=(), tail=0.0, lead=0.0):
        """Play clip `shot` from a to b (s) after `lead` s; (offset, fn) actions are relative
        to the moment the audio starts (negative offsets run during the lead)."""
        t0 = time.time() + lead
        events.append({"t": t0, "type": "say", "shot": shot, "a": a, "b": b})
        for off, fn in sorted(actions, key=lambda x: x[0]):
            off = max(off, -lead)
            until(t0 + off)
            fn()
        until(t0 + (b - a) + tail)

    # Start the take while the demo's own chaos run is idle and the badge reads CLEAN.
    page.wait_for_function("document.querySelector('#l-verdict').textContent.includes('running')", timeout=60000)
    page.wait_for_function("document.querySelector('#l-verdict').textContent.startsWith('clean')", timeout=60000)
    hold(0.6)

    cdp = ctx.new_cdp_session(page)

    def on_frame(ev):
        ts = ev["metadata"]["timestamp"]
        name = f"{len(frames):05d}.jpg"
        (FR / name).write_bytes(base64.b64decode(ev["data"]))
        frames.append({"f": name, "t": ts})
        try:
            cdp.send("Page.screencastFrameAck", {"sessionId": ev["sessionId"]})
        except Exception:
            pass

    cdp.on("Page.screencastFrame", on_frame)
    js("__v.cardIn(arguments[0], true)".replace("arguments[0]", json.dumps("")))  # black first frame
    cdp.send("Page.startScreencast", {"format": "jpeg", "quality": 94, "maxWidth": 1920, "maxHeight": 1080, "everyNthFrame": 1})
    T0 = time.time()
    events.append({"t": T0, "type": "start"})
    cam(960, 540, 1.0, 0)
    hold(0.3)
    js("h => __v.cardIn2(h)", TITLE_OPEN)
    hold(4.2)
    js("__v.cardOut()")
    cam(1020, 470, 1.06, 9.0)  # slow push-in over the whole dashboard while the hook is said
    hold(0.6)

    # 1. Hook
    d1 = dur("s1")
    seg("s1", 0, d1, [
        (w("s1", "rules") - 0.2, lambda: move("#s-rules", 1.1)),
        (w("s1", "exactly") - 0.6, lambda: move("#l-verdict", 1.0, 0.5, 0.9)),
    ], tail=0.5)

    # 2. Engine running: ticks, then the feed
    d2 = dur("s2")
    seg("s2", 0, d2, [
        (0.0, lambda: cam(960, 540, 1.0, 1.4)),
        (w("s2", "Four") - 0.5, lambda: move("#s-ticks", 0.9, 0.25, 0.75)),
        (w("s2", "Alerts") - 0.6, lambda: move("#feed .alert", 1.0, 0.45, 0.35)),
        (w("s2", "right") - 0.2, lambda: cam(1480, 560, 1.12, 1.6)),
    ], tail=0.3)

    # Scroll down to the builder (the feed column is sticky, it stays in view).
    cam(960, 540, 1.0, 1.4)
    js("__v.scrollToY(430, 1400)")
    move([700, 330], 1.4)
    hold(1.45)
    movel(page.get_by_role("button", name="Price crosses level"), 0.8)
    hold(0.6)

    # 3. Create a rule: split the line so each click has room to breathe
    c_btc, c_fifty, c_create = gap_before("s3", "Bitcoin"), gap_before("s3", "Fifty"), gap_before("s3", "Create")
    seg("s3", 0, c_btc, [
        (0.1, lambda: cam(873, 420, 1.1, 1.6)),
        (w("s3", "Price") - 0.05, click_here),
    ], tail=0.15)
    seg("s3", c_btc, c_fifty, [
        (-0.85, lambda: movel(page.locator("#picks").get_by_role("button", name="EVAL:BTC/USD", exact=True), 0.8)),
        (w("s3", "Bitcoin") - c_btc + 0.02, click_here),
    ], lead=0.9)
    seg("s3", c_fifty, c_create, [
        (-0.8, lambda: movel(page.locator("#builder input.numin").first, 0.75, 0.3, 0.5)),
        (-0.02, lambda: (click_here(), page.keyboard.type("50000", delay=80))),
    ], lead=0.8)
    seg("s3", c_create, dur("s3"), [
        (-0.8, lambda: movel(page.locator("#create"), 0.8)),
        (w("s3", "Create") - c_create + 0.02, click_here),
    ], tail=0.2, lead=0.85)

    # 4. It fires: wait for the first alert of the new rule
    t_wait = time.time()
    waitf("[...document.querySelectorAll('#feed .alert')].some(e => e.textContent.includes('above 50000'))", "fired")
    events.append({"t": time.time(), "type": "fired", "waited": round(time.time() - t_wait, 2)})
    js("""() => { const a=[...document.querySelectorAll('#feed .alert')].find(e=>e.textContent.includes('above 50000')); a.id='__fired'; }""")
    hold(0.3)
    seg("s4", 0, dur("s4"), [
        (0.0, lambda: cam(1060, 560, 1.08, 1.5)),
        (0.15, lambda: js("() => __v.highlight('fire', '#__fired', 'RULE FIRED', 8, 'left')")),
        (0.2, lambda: move("#__fired", 0.9, 0.62, 0.3)),
        (w("s4", "change") - 0.3, lambda: js("() => { const r=document.querySelector('#rules .rule, #rules > *'); if(r){r.id='__newrule'; __v.highlight('rule', '#__newrule', 'NEW RULE', 6);} }")),
        (w("s4", "change") - 0.2, lambda: move("#__newrule", 1.0, 0.35, 0.3)),
    ], tail=0.4)

    # 5. Back to the top
    seg("s5", 0, dur("s5"), [
        (0.0, lambda: (js("() => { __v.unhighlight('fire'); __v.unhighlight('rule'); }"), cam(960, 540, 1.0, 1.5))),
        (0.2, lambda: js("__v.scrollToY(0, 1500)")),
        (1.2, lambda: move("#r-go", 1.3)),
    ], tail=0.25)

    # 6. Chaos: press Run chaos, the lab kills the engine eight times on screen
    ours = "document.querySelector('#l-cfg').textContent.startsWith('seed 7,')"
    d6 = dur("s6")
    seg("s6", 0, d6, [
        (0.15, click_here),
        (0.8, lambda: cam(1060, 400, 1.07, 3.0)),
        (w("s6", "flash") - 0.4, lambda: move([1190, 395], 1.0)),
    ], tail=0.2)
    t_wait = time.time()
    waitf(ours + " && document.querySelector('#l-verdict').textContent.startsWith('clean')", "clean")
    events.append({"t": time.time(), "type": "clean", "waited": round(time.time() - t_wait, 2)})
    hold(0.5)

    # 7. Verdict
    d7 = dur("s7")
    seg("s7", 0, d7, [
        (0.0, lambda: cam(960, 540, 1.0, 1.4)),
        (0.1, lambda: js("() => __v.highlight('verdict', '#l-verdict', null, 6)")),
        (w("s7", "oracle") - 0.6, lambda: move("#l-exp", 1.0, 0.7, 0.6)),
        (w("s7", "Over") - 0.1, lambda: (js("() => { __v.unhighlight('verdict'); __v.highlight('exp', '#l-exp', 'EXPECTED', 8); }"),
                                         cam(1420, 300, 1.12, 1.5))),
        (w("s7", "same") - 0.4, lambda: move("#l-got", 0.9, 0.45, 0.6)),
        (w("s7", "same") - 0.1, lambda: js("() => __v.highlight('got', '#l-got', 'STORED', 8)")),
        (w("s7", "Lost") - 0.7, lambda: (js("() => { __v.unhighlight('exp'); __v.unhighlight('got'); }"),
                                         cam(873, 450, 1.1, 1.6), move("#c-lost .num", 1.0, 0.7, 0.55))),
        (w("s7", "Lost") - 0.05, lambda: js("() => __v.highlight('l', '#c-lost', 'LOST 0', 10)")),
        (w("s7", "Duplicated") - 0.45, lambda: move("#c-duplicated .num", 0.6, 0.7, 0.55)),
        (w("s7", "Duplicated") - 0.05, lambda: js("() => __v.highlight('d', '#c-duplicated', 'DUPLICATED 0', 10)")),
        (w("s7", "Extra") - 0.45, lambda: move("#c-extra .num", 0.6, 0.7, 0.55)),
        (w("s7", "Extra") - 0.05, lambda: js("() => __v.highlight('e', '#c-extra', 'EXTRA 0', 10)")),
    ], tail=0.6)

    # 8. Close
    d8 = dur("s8")
    seg("s8", 0, d8, [
        (0.0, lambda: cam(960, 540, 1.0, 2.0)),
        (0.6, lambda: js("() => { __v.unhighlight('l'); __v.unhighlight('d'); __v.unhighlight('e'); __v.highlight('verdict', '#l-verdict', null, 6); }")),
        (1.0, lambda: move([1640, 900], 1.6)),
        (d8 - 1.2, lambda: js("h => __v.cardIn2(h)", TITLE_CLOSE)),
    ], tail=0.0)
    hold(4.6)
    events.append({"t": time.time(), "type": "end"})
    cdp.send("Page.stopScreencast")
    hold(0.3)
    lab = page.evaluate("fetch('/lab').then(r => r.json())")
    ctx.close()
    browser.close()

(HERE / "events.json").write_text(json.dumps({"events": events, "frames": frames,
                                               "lab": {k: lab.get(k) for k in ("config", "kills", "torn_writes", "alerts_expected", "alerts_got", "lost", "duplicated", "extra", "verdict")}},
                                              indent=1), encoding="utf-8")
span = frames[-1]["t"] - frames[0]["t"]
print(f"{len(frames)} frames over {span:.1f} s ({len(frames) / span:.1f} fps avg)")
print(json.dumps([e for e in events if e["type"] in ("fired", "clean")]))
print(json.dumps((json.loads((HERE / "events.json").read_text()))["lab"]))
