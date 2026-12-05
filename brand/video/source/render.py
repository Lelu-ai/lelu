"""Render lelu.html frame-by-frame with headless Chrome and encode with ffmpeg.

usage: render.py <html> <out.mp4> [fps] [start] [end]
"""
import subprocess, sys, pathlib
import imageio_ffmpeg
from playwright.sync_api import sync_playwright

html = pathlib.Path(sys.argv[1]).resolve()
out = sys.argv[2]
fps = int(sys.argv[3]) if len(sys.argv) > 3 else 30
start = float(sys.argv[4]) if len(sys.argv) > 4 else 0.0
end = float(sys.argv[5]) if len(sys.argv) > 5 else None

ff = imageio_ffmpeg.get_ffmpeg_exe()
with sync_playwright() as p:
    b = p.chromium.launch(executable_path="/usr/bin/google-chrome", args=["--force-color-profile=srgb"])
    pg = b.new_page(viewport={"width": 1920, "height": 1080}, device_scale_factor=1)
    pg.goto(html.as_uri() + "?capture")
    pg.evaluate("window.ready")
    dur = end if end is not None else pg.evaluate("window.DURATION")
    n = int(round((dur - start) * fps))
    enc = subprocess.Popen([ff, "-y", "-loglevel", "error", "-f", "image2pipe", "-framerate", str(fps), "-c:v", "mjpeg", "-i", "-",
                            "-c:v", "libx264", "-preset", "slow", "-crf", "18", "-pix_fmt", "yuv420p", "-movflags", "+faststart", out],
                           stdin=subprocess.PIPE)
    for i in range(n):
        pg.evaluate(f"seek({start + i / fps})")
        enc.stdin.write(pg.screenshot(type="jpeg", quality=95))
        if i % (fps * 5) == 0:
            print(f"{i}/{n}", flush=True)
    enc.stdin.close(); enc.wait()
    b.close()
print("done", out)
