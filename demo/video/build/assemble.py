"""Builds demo/video/twelvedata-demo.mp4 from record.py's frames + events.

    python demo/video/build/assemble.py [fps]

Frames are resampled to constant fps by their capture timestamps; the virtual
camera (slow zooms/reframes logged by record.py) is applied with sub-pixel
bicubic affine transforms and minimum-jerk easing; each narration segment is
placed at the instant record.py started it.
"""

import json
import math
import subprocess
import sys
from pathlib import Path

from PIL import Image

FPS = int(sys.argv[1]) if len(sys.argv) > 1 else 60
HERE = Path(__file__).resolve().parent
OUT = HERE.parent / "twelvedata-demo.mp4"
W, H = 1920, 1080
data = json.loads((HERE / "events.json").read_text(encoding="utf-8"))
ev, frames = data["events"], data["frames"]
T0 = next(e["t"] for e in ev if e["type"] == "start")
T1 = next(e["t"] for e in ev if e["type"] == "end")
DUR = T1 - T0


def mj(k):
    k = min(1.0, max(0.0, k))
    return k * k * k * (10 - 15 * k + 6 * k * k)


# Camera timeline: each cam event eases from wherever the camera is to its target.
cams = sorted((e for e in ev if e["type"] == "cam"), key=lambda e: e["t"])


def _lerp(st, e, t):
    k = 1.0 if e["dur"] <= 0 else mj((t - (e["t"] - T0)) / e["dur"])
    return tuple(a + (b - a) * k for a, b in zip(st, (e["cx"], e["cy"], math.log(e["s"]))))


# A new move starts from wherever the previous (possibly unfinished) one had got to.
_starts = []
for idx, e in enumerate(cams):
    ts = e["t"] - T0
    _starts.append(_lerp(_starts[idx - 1], cams[idx - 1], ts) if idx else (W / 2, H / 2, 0.0))


def cam_at(t):
    idx = -1
    for k, e in enumerate(cams):
        if e["t"] - T0 <= t:
            idx = k
    if idx < 0:
        return W / 2, H / 2, 1.0
    cx, cy, ls = _lerp(_starts[idx], cams[idx], t)
    return cx, cy, math.exp(ls)


def render(img, t):
    cx, cy, s = cam_at(t)
    if abs(s - 1) < 1e-4:
        return img
    cw, ch = W / s, H / s
    x0 = min(max(cx - cw / 2, 0), W - cw)
    y0 = min(max(cy - ch / 2, 0), H - ch)
    return img.transform((W, H), Image.AFFINE, (1 / s, 0, x0, 0, 1 / s, y0), resample=Image.BICUBIC)


# Audio: one input per narration segment, delayed to its start.
says = [e for e in ev if e["type"] == "say"]
inputs, filters, labels = [], [], []
for i, e in enumerate(says):
    inputs += ["-i", str(HERE / "vo" / f"{e['shot']}.mp3")]
    d = round((e["t"] - T0) * 1000)
    ln = e["b"] - e["a"]
    filters.append(f"[{i + 1}:a]atrim={e['a']:.3f}:{e['b']:.3f},asetpts=PTS-STARTPTS,"
                   f"afade=t=in:d=0.015,afade=t=out:st={max(0, ln - 0.03):.3f}:d=0.03,adelay={d}|{d}[a{i}]")
    labels.append(f"[a{i}]")
filters.append("".join(labels) + f"amix=inputs={len(labels)}:normalize=0,apad,atrim=0:{DUR:.3f},"
               "loudnorm=I=-16:TP=-1.5:LRA=7,aresample=48000[aout]")

cmd = ["ffmpeg", "-y", "-v", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}", "-r", str(FPS), "-i", "-",
       *inputs, "-filter_complex", ";".join(filters), "-map", "0:v", "-map", "[aout]",
       "-c:v", "libx264", "-preset", "medium", "-crf", "17", "-pix_fmt", "yuv420p", "-profile:v", "high",
       "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", "-shortest", str(OUT)]
ff = subprocess.Popen(cmd, stdin=subprocess.PIPE)

n = int(DUR * FPS)
j, cache_name, cache_img = 0, None, None
for i in range(n):
    t = i / FPS
    while j + 1 < len(frames) and frames[j + 1]["t"] - T0 <= t:
        j += 1
    name = frames[j]["f"]
    if name != cache_name:
        cache_img = Image.open(HERE / "frames" / name).convert("RGB")
        cache_name = name
    ff.stdin.write(render(cache_img, t).tobytes())
    if i % (FPS * 10) == 0:
        print(f"{t:5.1f}/{DUR:.1f} s", flush=True)
ff.stdin.close()
ff.wait()
print("wrote", OUT, f"{OUT.stat().st_size / 1e6:.1f} MB", f"{DUR:.1f} s", "rc", ff.returncode)
