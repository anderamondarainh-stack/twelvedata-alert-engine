"""Original soft electronic bed + sound design for the edit, synthesised from scratch.

    python demo/video/build/music.py

No samples, no third-party audio: every sound is generated here with numpy, so the
track is our own work (released CC0 with the repo). Section changes follow
demo/video/edit/src/timeline.json. Writes build/audio/music.wav and build/audio/sfx.wav
(48 kHz stereo float32 WAV).
"""
import json
from pathlib import Path

import numpy as np
from scipy.io import wavfile
from scipy.signal import butter, fftconvolve, sosfilt

HERE = Path(__file__).resolve().parent
TL = json.loads((HERE.parent / "edit" / "src" / "timeline.json").read_text(encoding="utf-8"))
SR = 48000
DUR = TL["total"]
N = int(DUR * SR)
BEAT = 60 / TL["bpm"]
rng = np.random.default_rng(7)


def hz(m):
    return 440.0 * 2 ** ((m - 69) / 12)


def lp(x, f, order=2):
    return sosfilt(butter(order, f, "low", fs=SR, output="sos"), x)


def hp(x, f, order=2):
    return sosfilt(butter(order, f, "high", fs=SR, output="sos"), x)


def env_ad(n, a, d):
    t = np.arange(n) / SR
    e = np.minimum(1, t / max(a, 1e-4)) * np.exp(-t / d)
    return e


def ramp(t, pts):
    """Piecewise-linear automation, pts = [(time, value), ...]."""
    xs, ys = zip(*pts)
    return np.interp(t, xs, ys)


t = np.arange(N) / SR
# Am9 - Fmaj7 - Cmaj7 - G6, two bars each.
CHORDS = [(45, [57, 60, 64, 67, 71]), (41, [53, 57, 60, 64, 69]), (48, [55, 59, 60, 64, 67]), (43, [55, 59, 62, 64, 66])]
CH_LEN = 8 * BEAT

# ---- pad: detuned saws, low-passed, chord crossfades ----------------------
pad = np.zeros(N)
nseg = int(np.ceil(DUR / CH_LEN)) + 1
fade = 0.6
for k in range(nseg):
    st = k * CH_LEN
    root, notes = CHORDS[k % 4]
    if k * CH_LEN >= DUR:
        break
    a, b = int(max(0, st - fade) * SR), int(min(DUR, st + CH_LEN + fade) * SR)
    tt = np.arange(b - a) / SR
    seg = np.zeros(b - a)
    for m in notes:
        for det in (-0.09, 0.0, 0.1):
            f = hz(m + det)
            ph = rng.random()
            seg += 2 * ((f * tt + ph) % 1.0) - 1
    w = np.ones(b - a)
    nf = int(fade * SR)
    w[:nf] = np.sin(np.linspace(0, np.pi / 2, nf)) ** 2
    w[-nf:] = np.cos(np.linspace(0, np.pi / 2, nf)) ** 2
    pad[a:b] += seg * w
pad = lp(pad, 900, 4) * 0.022
# slow breathing filter feel
pad *= 0.85 + 0.15 * np.sin(2 * np.pi * t / (CH_LEN * 2))

# ---- sub bass: root on each beat, sidechain-pumped -----------------------
bass = np.zeros(N)
for k in range(nseg):
    root = CHORDS[k % 4][0]
    a, b = int(k * CH_LEN * SR), int(min(DUR, (k + 1) * CH_LEN) * SR)
    if a >= N:
        break
    tt = np.arange(b - a) / SR
    bass[a:b] = np.sin(2 * np.pi * hz(root - 12 + 12) * tt) * 0.9 + 0.1 * np.sin(2 * np.pi * hz(root + 12) * tt)
pump = 1 - 0.55 * np.exp(-((t % BEAT) / 0.11))
bass = lp(bass, 220) * pump * 0.11

# ---- pluck arpeggio (8ths) with echo --------------------------------------
arp = np.zeros(N)
step = BEAT / 2
pat = [0, 2, 1, 3, 2, 4, 1, 3]
nst = int(DUR / step)
pl = int(0.5 * SR)
for i in range(nst):
    st = i * step
    k = int(st // CH_LEN)
    notes = CHORDS[k % 4][1]
    m = notes[pat[i % 8] % len(notes)] + 12
    a = int(st * SR)
    n = min(pl, N - a)
    if n <= 0:
        break
    tt = np.arange(n) / SR
    tone = np.sin(2 * np.pi * hz(m) * tt) + 0.25 * np.sin(2 * np.pi * 2 * hz(m) * tt)
    acc = 1.0 if i % 2 == 0 else 0.7
    arp[a:a + n] += tone * env_ad(n, 0.004, 0.16) * acc
arp = lp(arp, 3500)
echo = np.zeros(N)
dl = int(3 * step * SR / 2)
for r in range(1, 5):
    echo[dl * r:] += arp[: N - dl * r] * (0.38 ** r)
arp = (arp + echo) * 0.05

# ---- drums: soft kick + hats ---------------------------------------------
kick = np.zeros(N)
hat = np.zeros(N)
kn = int(0.35 * SR)
tk = np.arange(kn) / SR
kick_s = np.sin(2 * np.pi * (45 * tk + (110 - 45) * 0.045 * (1 - np.exp(-tk / 0.045)))) * env_ad(kn, 0.002, 0.12)
hn = int(0.09 * SR)
hat_s = hp(rng.standard_normal(hn), 7000) * env_ad(hn, 0.001, 0.02)
for i in range(int(DUR / BEAT)):
    st = i * BEAT
    a = int(st * SR)
    if a + kn < N:
        kick[a:a + kn] += kick_s
    a2 = int((st + BEAT / 2) * SR)
    if a2 + hn < N:
        hat[a2:a2 + hn] += hat_s
kick *= 0.30
hat *= 0.05

# ---- arrangement (edit timeline) ------------------------------------------
V = TL["videoIn"]
bI, bO = TL["breakIn"], TL["breakOut"]
kI, kO = TL["killsIn"], TL["killsOut"]
vI, vO = TL["verdictIn"], TL["verdictOut"]
C, T = TL["closeAt"], DUR
g_pad = ramp(t, [(0, 0), (2.5, 0.9), (V, 1), (bI, 1), (bI + 0.3, 0.6), (kO, 0.7), (vI, 1.1), (vO, 1), (C, 1), (T - 2.5, 1), (T, 0)])
g_bass = ramp(t, [(0, 0), (V - 0.5, 0), (V + 1, 1), (bI - 0.2, 1), (bI, 0), (bO, 0), (kI + 0.4, 1.1), (kO, 1.1), (kO + 1, 0.8), (vI, 0), (vO, 0), (vO + 1, 0.8), (T - 3, 0.8), (T - 1, 0)])
g_arp = ramp(t, [(0, 0), (V, 0), (V + 4, 0.8), (bI - 0.2, 0.9), (bI, 0.2), (bO, 0.2), (kI + 0.4, 1), (kO, 1), (vI, 0.4), (vO, 0.6), (C, 0.7), (T - 2, 0.3), (T, 0)])
g_kick = ramp(t, [(0, 0), (kI + 0.3, 0), (kI + 0.5, 1), (kO, 1), (kO + 0.4, 0), (T, 0)])
g_hat = ramp(t, [(0, 0), (V + 8, 0), (V + 12, 0.6), (bI, 0.6), (bI + 0.1, 0), (kI + 0.4, 1), (kO, 1), (kO + 0.5, 0.4), (vI, 0), (vO, 0), (vO + 2, 0.4), (C, 0.4), (C + 1, 0), (T, 0)])
mono = pad * g_pad + bass * g_bass + arp * g_arp + kick * g_kick + hat * g_hat

# stereo: arp/hat panned by echo offset, pad widened with a short Haas delay
L = mono.copy()
R = mono.copy()
hd = int(0.012 * SR)
R[hd:] = 0.7 * mono[hd:] + 0.3 * (pad * g_pad)[:-hd] + 0.3 * (arp * g_arp)[:-hd]
L = 0.85 * L + 0.15 * np.roll(arp * g_arp, int(0.18 * SR))

# small room reverb
irn = int(2.2 * SR)
ir = rng.standard_normal(irn) * np.exp(-np.arange(irn) / SR / 0.55)
ir = lp(ir, 5000) / np.sqrt((ir ** 2).sum())
L = L + 0.22 * fftconvolve(L, ir)[:N]
R = R + 0.22 * fftconvolve(R, np.roll(ir, 97))[:N]
mus = np.stack([L, R], 1)
mus /= np.abs(mus).max() / 0.6
mus[-int(0.06 * SR):] *= np.linspace(1, 0, int(0.06 * SR))[:, None]

# ---- sound design ---------------------------------------------------------
sfx = np.zeros(N)


def put(x, at, gain=1.0):
    a = int(at * SR)
    n = min(len(x), N - a)
    if n > 0 and a >= 0:
        sfx[a:a + n] += x[:n] * gain


def whoosh(d=0.9, rev=False):
    n = int(d * SR)
    x = rng.standard_normal(n)
    e = np.sin(np.linspace(0, np.pi, n)) ** 2
    out = np.zeros(n)
    # sweeping band: crossfade between filtered versions
    lo, hi = lp(x, 900), hp(lp(x, 6000), 1500)
    k = np.linspace(0, 1, n)
    out = (lo * (1 - k) + hi * k) * e
    return out[::-1] if rev else out


def impact(f=55, d=1.2):
    n = int(d * SR)
    tt = np.arange(n) / SR
    body = np.sin(2 * np.pi * (f * tt + 60 * 0.03 * (1 - np.exp(-tt / 0.03)))) * np.exp(-tt / 0.35)
    click = hp(rng.standard_normal(n), 2000) * np.exp(-tt / 0.012) * 0.5
    return body + click


def chime(m, d=1.6):
    n = int(d * SR)
    tt = np.arange(n) / SR
    f = hz(m)
    return (np.sin(2 * np.pi * f * tt) + 0.4 * np.sin(2 * np.pi * 2.76 * f * tt) * np.exp(-tt / 0.12)) * np.exp(-tt / 0.5)


def tick(d=0.04):
    n = int(d * SR)
    tt = np.arange(n) / SR
    return np.sin(2 * np.pi * 2400 * tt) * np.exp(-tt / 0.006)


def glitch_hit(d=0.22):
    n = int(d * SR)
    tt = np.arange(n) / SR
    sq = np.sign(np.sin(2 * np.pi * 90 * tt)) * np.exp(-tt / 0.06)
    nz = lp(rng.standard_normal(n), 3000) * np.exp(-tt / 0.03)
    return lp(sq, 1600) * 0.6 + nz * 0.6


# opening: riser into title, hit on the title
put(whoosh(2.2, rev=True), 0.3, 0.25)
put(impact(50), 2.45, 0.5)
put(whoosh(0.9), V - 0.45, 0.35)            # title -> live UI
for at, _, _ in TL["chapters"]:
    put(tick(), at, 0.25)
put(impact(62, 0.9), TL["fired"], 0.45)       # RULE FIRED
put(chime(81), TL["fired"] + 0.05, 0.12)
put(whoosh(0.7), bI - 0.35, 0.35)             # into "when things break?"
put(impact(45), TL["breakWords"][-1][0], 0.55)
put(whoosh(0.6, rev=True), bO - 0.55, 0.3)
for k in TL["kills"]:
    put(glitch_hit(), k, 0.42)
put(whoosh(0.9), vI - 0.4, 0.3)
for i in range(18):                           # counter ticks
    put(tick(0.02), TL["countA"] + i * 0.075, 0.09)
for z, m in zip(TL["zeros"], (76, 79, 84)):
    put(impact(70, 0.7), z, 0.32)
    put(chime(m), z, 0.16)
put(whoosh(1.0), C - 0.5, 0.35)
put(chime(69, 2.4), C + 0.6, 0.12)
sfx = np.stack([sfx, sfx], 1)
sfx = np.clip(sfx, -0.95, 0.95)

out = HERE / "audio"
out.mkdir(exist_ok=True)
wavfile.write(out / "music.wav", SR, mus.astype(np.float32))
wavfile.write(out / "sfx.wav", SR, sfx.astype(np.float32))
print("music.wav + sfx.wav", f"{DUR:.1f} s")
