"""Audio for the edit: narration placed on the recorded take's timings, original music
ducked under it (sidechain), sound design, master, muxed onto the Remotion render.

    python demo/video/build/mix_edit.py [--vo vo] [--video edit/out/edit-video.mp4] [--out ../twelvedata-demo-edit.mp4]

--vo vo      the placeholder (edge-tts) narration used for the take (default)
--vo vo_el   a regenerated narration (swap-voz-elevenlabs.py). Each segment of the take is
             mapped onto the new audio by word index (vo/<shot>.words.json -> vo_el/<shot>.words.json),
             starts at the same instant and is gently sped up (<= 1.2x) only if it would run
             into the next one.
Video is copied untouched (no re-render).
"""
import argparse
import json
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
VIDEO_DIR = HERE.parent
TL = json.loads((VIDEO_DIR / "edit" / "src" / "timeline.json").read_text(encoding="utf-8"))

ap = argparse.ArgumentParser()
ap.add_argument("--vo", default="vo")
ap.add_argument("--video", default=str(VIDEO_DIR / "edit" / "out" / "edit-video.mp4"))
ap.add_argument("--out", default=str(VIDEO_DIR / "twelvedata-demo-edit.mp4"))
args = ap.parse_args()

vo_dir = HERE / args.vo
base_dir = HERE / "vo"
for need in (Path(args.video), HERE / "audio" / "music.wav", HERE / "audio" / "sfx.wav"):
    if not need.exists():
        sys.exit(f"missing {need} (render the edit / run music.py first)")

data = json.loads((HERE / "events.json").read_text(encoding="utf-8"))
ev = data["events"]
T0 = next(e["t"] for e in ev if e["type"] == "start")
says = [e for e in ev if e["type"] == "say"]
OFF = TL["off"]
END = TL["total"]


def words(d, shot):
    return json.loads((d / f"{shot}.words.json").read_text(encoding="utf-8"))


def dur(p):
    r = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", str(p)],
                       capture_output=True, text=True)
    return float(r.stdout.strip())


segs = []  # (file, a, b, start_in_edit, tempo)
for i, e in enumerate(says):
    a, b = e["a"], e["b"]
    if vo_dir != base_dir:
        old, new = words(base_dir, e["shot"]), words(vo_dir, e["shot"])
        first = next(k for k, w in enumerate(old) if w["t"] >= a - 0.05)
        last = max(k for k, w in enumerate(old) if w["e"] <= b + 0.05)
        if len(new) != len(old):
            print(f"warning: {e['shot']} has {len(new)} words vs {len(old)} in the take; mapping by position", file=sys.stderr)
        first, last = min(first, len(new) - 1), min(last, len(new) - 1)
        prev_end = new[first - 1]["e"] if first > 0 else 0.0
        a = max(prev_end, new[first]["t"] - 0.08) if first > 0 else 0.0
        b = min(new[last]["e"] + 0.15, dur(vo_dir / f"{e['shot']}.mp3")) if last == len(new) - 1 else \
            min(new[last]["e"] + 0.1, new[last + 1]["t"])
    start = e["t"] - T0 + OFF
    nxt = (says[i + 1]["t"] - T0 + OFF) if i + 1 < len(says) else END - 1.0
    room = nxt - start - 0.12
    tempo = 1.0
    if b - a > room:
        tempo = min(1.2, (b - a) / room)
        if (b - a) / tempo > room + 0.05:
            print(f"warning: {e['shot']} still overruns by {(b - a) / tempo - room:.2f} s at 1.2x", file=sys.stderr)
    segs.append((vo_dir / f"{e['shot']}.mp3", a, b, start, tempo))

inputs = ["-i", args.video, "-i", str(HERE / "audio" / "music.wav"), "-i", str(HERE / "audio" / "sfx.wav")]
f, labels = [], []
for i, (p, a, b, st, tempo) in enumerate(segs):
    inputs += ["-i", str(p)]
    ln = (b - a) / tempo
    d = round(st * 1000)
    tp = f",atempo={tempo:.4f}" if tempo > 1.0001 else ""
    f.append(f"[{i + 3}:a]aresample=48000,aformat=channel_layouts=stereo,atrim={a:.3f}:{b:.3f},asetpts=PTS-STARTPTS{tp},"
             f"afade=t=in:d=0.015,afade=t=out:st={max(0, ln - 0.04):.3f}:d=0.04,adelay={d}|{d},asetpts=N/SR/TB[v{i}]")
    # ^ adelay can emit its padding without PTS (seen after a mid-file atrim/atempo); amix then
    #   drops the delay and the whole voice bus slides early. Restamping by sample count fixes it.
    labels.append(f"[v{i}]")
# voice bus: presence EQ + gentle compression, then split (one for the mix, one as the duck key)
f.append("".join(labels) + f"amix=inputs={len(labels)}:normalize=0,apad,atrim=0:{END:.3f},"
         "highpass=f=80,equalizer=f=3000:t=q:w=1.2:g=2,acompressor=threshold=0.1:ratio=3:attack=5:release=120:makeup=1.6,"
         "asplit=2[vo][key]")
# music: -9..-10 dB extra under the voice, release slow enough to avoid pumping between phrases
f.append("[1:a]volume=0.55[mus]")
f.append("[mus][key]sidechaincompress=threshold=0.02:ratio=10:attack=40:release=450:knee=4,asplit=2[duck][duckstem]")
f.append("[2:a]volume=0.9[sfx]")
f.append(f"[vo][duck][sfx]amix=inputs=3:normalize=0,atrim=0:{END:.3f},"
         "loudnorm=I=-14:TP=-1.5:LRA=9,aresample=48000,alimiter=limit=0.8:level=false[aout]")

wav = HERE / "audio" / f"mix-{args.vo}.wav"
subprocess.run(["ffmpeg", "-y", "-v", "error", *inputs, "-filter_complex", ";".join(f), "-map", "[aout]",
                "-c:a", "pcm_s16le", str(wav),
                "-map", "[duckstem]", "-c:a", "pcm_s16le", str(HERE / "audio" / "stem-music-ducked.wav")], check=True)
subprocess.run(["ffmpeg", "-y", "-v", "error", "-i", args.video, "-i", str(wav), "-map", "0:v", "-map", "1:a",
                "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-shortest", "-movflags", "+faststart", args.out], check=True)
out = Path(args.out)
print("wrote", out, f"{out.stat().st_size / 1e6:.1f} MB", f"{dur(out):.2f} s",
      "| tempo>1 on:", [s[0].stem for s in segs if s[4] > 1.0001] or "none")
