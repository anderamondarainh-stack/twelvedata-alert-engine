# Demo video

Outputs, none versioned (binaries are git-ignored):

- `twelvedata-demo.mp4`: the recorded take (89.6 s, 1080p60). Pipeline in `build/`: `vo_edge.py` → `record.py` → `assemble.py`.
- `twelvedata-demo-edit.mp4`: the edit (92 s, 1080p30) built on top of that take, narrated with ElevenLabs (voice Brian). The edge-tts placeholder version is kept as `twelvedata-demo-edit.prev.mp4`.
- `twelvedata-demo-final-tg.mp4`: the same edit re-encoded for Telegram (1080p, h264 CRF 26, ~15 MB):
  `ffmpeg -i twelvedata-demo-edit.mp4 -c:v libx264 -preset slow -crf 26 -pix_fmt yuv420p -c:a aac -b:a 160k -movflags +faststart twelvedata-demo-final-tg.mp4`

## Rebuilding the edit

```powershell
cd demo/video/edit; npm i; npm run render   # Remotion -> edit/out/edit-video.mp4 (no audio, ~6 min)
cd ..; python build/music.py                # original music + sound design -> build/audio/
python build/mix_edit.py                    # narration on the take's timings + ducked music -> twelvedata-demo-edit.mp4
```

All timings (opening, RULE FIRED, the 8 kills, the verdict, the closing) are in `edit/src/timeline.json`, which both the video and the audio scripts read. `node edit/stills.mjs 40.3 73` renders single frames for review.

## Changing the voice

```powershell
$env:ELEVENLABS_API_KEY = '<key>'
python demo/video/build/swap-voz-elevenlabs.py   # [--voice <voice_id>], default Brian
```

It generates the lines with ElevenLabs into `build/vo_el/`, puts each segment back at the same instant as in the take (word by word; speeds up <= 1.2x only if a line would run into the next) and re-exports the edit. The video track is copied, not re-rendered. Without the key it exits with a message and changes nothing. `--keep-vo` re-mixes the lines already in `build/vo_el/` without calling the API.

## Music licence

The music and sound effects are synthesised from scratch by `build/music.py` (numpy, no samples or third-party audio). They are original to this repo and released under CC0.
