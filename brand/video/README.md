# Lelu explainer video

A 90-second explainer: why agents need an authorization step, the four decisions Lelu returns, the layered checks, the audit log, and how to start. It has no audio and all text is on screen, so it works when autoplayed muted.

| File | Use |
|---|---|
| `lelu-explainer-1080p.mp4` | Website, LinkedIn, X (1920×1080, 30 fps) |
| `lelu-explainer-720p-readme.mp4` | GitHub README upload (1280×720, about 1 MB) |
| `lelu-explainer-poster.jpg` | Thumbnail / `poster` image |

## Editing and re-rendering

The video is an HTML page, `source/lelu.html`. Open it in a browser to watch a live preview. Scene text and timings are in the page; each scene's start and end times are set in the script at the bottom.

To render an MP4, use Python with Google Chrome installed:

```bash
python3 -m venv .venv && .venv/bin/pip install playwright imageio-ffmpeg
.venv/bin/python source/render.py source/lelu.html lelu-explainer-1080p.mp4 30
```

The render script uses Chrome at `/usr/bin/google-chrome`; change `executable_path` in `render.py` if yours is elsewhere. Rendering takes about 7 minutes.

Fonts: Inter and JetBrains Mono (SIL Open Font License, see `source/fonts/*/LICENSE`).
