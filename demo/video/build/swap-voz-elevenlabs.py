"""One command to replace the placeholder narration of the edit with an ElevenLabs voice.

    python demo/video/build/swap-voz-elevenlabs.py [--voice VOICE_ID] [--keep-vo]

Needs ELEVENLABS_API_KEY in the environment (read from there only; never printed or
written anywhere). Without it, the script stops with a message and changes nothing.

What it does:
1. Generates every line of lines.json with ElevenLabs (eleven_multilingual_v2, default
   voice "Brian", a deep premium male narrator) into build/vo_el/ with word timings.
   The placeholder take in build/vo/ is left untouched.
2. Re-places each narration segment at the same instant as in the take (mapping by
   word index; a segment is sped up <= 1.2x only if it would run into the next one).
3. Re-mixes music + ducking + sound design and re-exports demo/video/twelvedata-demo-edit.mp4
   (the video track is copied, no re-render). The previous MP4 is kept as
   twelvedata-demo-edit.prev.mp4.
"""
import argparse
import base64
import json
import os
import shutil
import subprocess
import sys
import urllib.error
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
VIDEO = HERE.parent
OUT_MP4 = VIDEO / "twelvedata-demo-edit.mp4"
EDIT_VIDEO = VIDEO / "edit" / "out" / "edit-video.mp4"

ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
ap.add_argument("--voice", default="nPczCjzI2devNBz1zQrb", help="ElevenLabs voice_id (default: Brian)")
ap.add_argument("--keep-vo", action="store_true", help="reuse build/vo_el/ if it is already complete (no API calls)")
args = ap.parse_args()

KEY = os.environ.get("ELEVENLABS_API_KEY", "").strip()
if not KEY and not args.keep_vo:
    print("ELEVENLABS_API_KEY no esta en el entorno: no se cambia nada.\n"
          "La edicion actual (voz provisional) sigue intacta en demo/video/twelvedata-demo-edit.mp4.\n"
          "Para cambiar la voz:  $env:ELEVENLABS_API_KEY = '<key>'  y vuelve a ejecutar este script.")
    sys.exit(2)
if not EDIT_VIDEO.exists():
    print(f"Falta el video de la edicion ({EDIT_VIDEO}). Renderizalo antes: cd demo/video/edit; npm run render")
    sys.exit(3)

lines = json.loads((HERE / "lines.json").read_text(encoding="utf-8"))
vo_el = HERE / "vo_el"
vo_el.mkdir(exist_ok=True)


def tts(text, prev, nxt):
    body = {"text": text, "model_id": "eleven_multilingual_v2",
            "voice_settings": {"stability": 0.45, "similarity_boost": 0.8, "style": 0.2, "use_speaker_boost": True, "speed": 1.0}}
    if prev:
        body["previous_text"] = prev
    if nxt:
        body["next_text"] = nxt
    req = urllib.request.Request(
        f"https://api.elevenlabs.io/v1/text-to-speech/{args.voice}/with-timestamps?output_format=mp3_44100_192",
        data=json.dumps(body).encode(), headers={"xi-api-key": KEY, "Content-Type": "application/json"})
    try:
        return json.load(urllib.request.urlopen(req, timeout=120))
    except urllib.error.HTTPError as e:  # report the API's reason, never the key
        detail = e.read().decode("utf-8", "replace")[:300]
        print(f"ElevenLabs rechazo la peticion (HTTP {e.code}): {detail}\nNo se ha cambiado la edicion.")
        sys.exit(4)
    except urllib.error.URLError as e:
        print(f"No se pudo contactar con ElevenLabs ({e.reason}). No se ha cambiado la edicion.")
        sys.exit(4)


def words_from_alignment(al):
    ch, st, en = al["characters"], al["character_start_times_seconds"], al["character_end_times_seconds"]
    words, cur = [], None
    for c, a, b in zip(ch, st, en):
        if c.isspace():
            if cur:
                words.append(cur)
                cur = None
            continue
        if cur is None:
            cur = {"w": "", "t": a, "e": b}
        cur["w"] += c
        cur["e"] = b
    if cur:
        words.append(cur)
    for w in words:
        w["w"] = w["w"].strip(".,!?")
    return [w for w in words if w["w"]]


keys = list(lines)
complete = all((vo_el / f"{k}.mp3").exists() and (vo_el / f"{k}.words.json").exists() for k in keys)
if not (args.keep_vo and complete):
    if not KEY:
        print("--keep-vo pedido pero build/vo_el/ esta incompleto y no hay ELEVENLABS_API_KEY.")
        sys.exit(2)
    for i, k in enumerate(keys):
        r = tts(lines[k], lines[keys[i - 1]] if i else None, lines[keys[i + 1]] if i + 1 < len(keys) else None)
        (vo_el / f"{k}.mp3").write_bytes(base64.b64decode(r["audio_base64"]))
        w = words_from_alignment(r["alignment"])
        (vo_el / f"{k}.words.json").write_text(json.dumps(w), encoding="utf-8")
        print(f"{k}: {len(w)} palabras, {w[-1]['e']:.2f} s")

py = sys.executable
if not (HERE / "audio" / "music.wav").exists():
    subprocess.run([py, str(HERE / "music.py")], check=True)
tmp = VIDEO / "twelvedata-demo-edit.new.mp4"
subprocess.run([py, str(HERE / "mix_edit.py"), "--vo", "vo_el", "--out", str(tmp)], check=True)
if OUT_MP4.exists():
    shutil.move(str(OUT_MP4), str(VIDEO / "twelvedata-demo-edit.prev.mp4"))
shutil.move(str(tmp), str(OUT_MP4))
print(f"Listo: {OUT_MP4} con voz ElevenLabs ({args.voice}). Anterior: twelvedata-demo-edit.prev.mp4")
