"""Final narration with ElevenLabs (replaces the edge-tts placeholder in vo/).

    set ELEVENLABS_API_KEY in the environment (never printed), then:
    python demo/video/build/vo_elevenlabs.py [voice_id]
    python demo/video/build/record.py && python demo/video/build/assemble.py

Default voice: "Brian" (premade, deep American male narrator). Model
eleven_multilingual_v2. Writes vo/<shot>.mp3 + vo/<shot>.words.json (word
timings from the character alignment), which record.py uses to land each action
on its word.
"""
import base64, json, os, sys, urllib.request
from pathlib import Path

KEY = os.environ.get("ELEVENLABS_API_KEY") or sys.exit("ELEVENLABS_API_KEY not set")
VOICE = sys.argv[1] if len(sys.argv) > 1 else "nPczCjzI2devNBz1zQrb"  # Brian
HERE = Path(__file__).parent; OUT = HERE / "vo"; OUT.mkdir(exist_ok=True)
lines = json.loads((HERE / "lines.json").read_text(encoding="utf-8"))
prev = None
for k, text in lines.items():
    body = {"text": text, "model_id": "eleven_multilingual_v2",
            "voice_settings": {"stability": 0.42, "similarity_boost": 0.8, "style": 0.22, "use_speaker_boost": True, "speed": 1.0}}
    if prev: body["previous_text"] = prev  # keeps the delivery continuous across shots
    req = urllib.request.Request(f"https://api.elevenlabs.io/v1/text-to-speech/{VOICE}/with-timestamps?output_format=mp3_44100_192",
                                 data=json.dumps(body).encode(), headers={"xi-api-key": KEY, "Content-Type": "application/json"})
    r = json.load(urllib.request.urlopen(req))
    (OUT / f"{k}.mp3").write_bytes(base64.b64decode(r["audio_base64"]))
    al = r["alignment"]; ch, st, en = al["characters"], al["character_start_times_seconds"], al["character_end_times_seconds"]
    words, cur = [], None
    for c, a, b in zip(ch, st, en):
        if c.isspace():
            if cur: words.append(cur); cur = None
            continue
        if cur is None: cur = {"w": "", "t": a, "e": b}
        cur["w"] += c; cur["e"] = b
    if cur: words.append(cur)
    for x in words: x["w"] = x["w"].strip(".,!?")
    (OUT / f"{k}.words.json").write_text(json.dumps(words), encoding="utf-8")
    prev = text
    print(k, "ok", round(words[-1]["e"], 2), "s")
