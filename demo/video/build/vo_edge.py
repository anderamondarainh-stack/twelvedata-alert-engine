"""Placeholder narration (edge-tts neural male). Writes vo/<id>.mp3 + vo/<id>.words.json."""
import asyncio, json, sys
from pathlib import Path
import edge_tts
VOICE = sys.argv[1] if len(sys.argv) > 1 else "en-US-AndrewMultilingualNeural"
HERE = Path(__file__).parent; OUT = HERE / "vo"; OUT.mkdir(exist_ok=True)
lines = json.loads((HERE / "lines.json").read_text(encoding="utf-8"))
async def one(k, text):
    c = edge_tts.Communicate(text, VOICE, rate="+0%", boundary="WordBoundary")
    words = []
    with open(OUT / f"{k}.mp3", "wb") as f:
        async for ch in c.stream():
            if ch["type"] == "audio": f.write(ch["data"])
            elif ch["type"] == "WordBoundary":
                words.append({"w": ch["text"], "t": ch["offset"] / 1e7, "e": (ch["offset"] + ch["duration"]) / 1e7})
    (OUT / f"{k}.words.json").write_text(json.dumps(words), encoding="utf-8")
async def main():
    for k, t in lines.items():
        if (OUT / f"{k}.mp3").exists() and (OUT / f"{k}.mp3").stat().st_size > 1000: continue
        for i in range(6):
            try: await one(k, t); break
            except Exception as e: print(k, "retry", i, type(e).__name__); await asyncio.sleep(4 + 4 * i)
asyncio.run(main())
