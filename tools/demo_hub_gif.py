"""Record docs/hub-demo.gif from the live demo of the hub: one screenshot per view.

    python tools/demo_hub_gif.py [OUT.gif]      (default: docs/hub-demo.gif)

Needs a Chromium-based browser (Edge, Chrome; TASKGRAPH_BROWSER picks one) and Pillow 9.1+.
Run it by hand after the hub's pages or examples/hub-demo change, and commit the GIF.
"""
from __future__ import annotations

import functools
import http.server
import sys
import tempfile
import threading
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / "tools"))

import demo_site  # noqa: E402
from tests.browser import run_headless  # noqa: E402

try:
    from PIL import Image
except ImportError:  # pragma: no cover
    sys.exit("error: Pillow is needed: python -m pip install pillow")

SIZE = (1280, 760)
VIEWS = [                       # (path under hub/, how long it shows in ms)
    ("", 3200),                 # every graph
    ("g/shop1/", 2600),         # one graph
    ("g/shop1/#O2", 3200),      # an item that waits on you: its question, answer, history
    ("g/shop1/?notes=1", 3200),  # the journal
    ("g/refunds2/", 3600),      # a subgraph, with the graph it belongs to above
]


class _Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass


def main(argv: list[str]) -> int:
    out = Path(argv[0]) if argv else ROOT / "docs" / "hub-demo.gif"
    with tempfile.TemporaryDirectory() as tmp:
        demo_site.build(Path(tmp) / "site")
        server = http.server.ThreadingHTTPServer(
            ("127.0.0.1", 0), functools.partial(_Quiet, directory=str(Path(tmp) / "site")))
        threading.Thread(target=server.serve_forever, daemon=True).start()
        base = "http://127.0.0.1:%d/hub/" % server.server_address[1]
        shots = []
        try:
            for n, (path, _) in enumerate(VIEWS, 1):
                png = Path(tmp) / f"view{n:02}.png"
                run_headless(["--hide-scrollbars", "--lang=en-US", "--window-size=%d,%d" % SIZE,
                              "--virtual-time-budget=2500", "--screenshot=" + str(png), base + path])
                if not png.is_file():
                    raise RuntimeError(f"no screenshot of {path or 'the overview'}")
                shots.append(Image.open(png).convert("RGB"))
        finally:
            server.shutdown()
            server.server_close()
        # one palette from all views, so every state color keeps its own entry
        strip = Image.new("RGB", (SIZE[0], SIZE[1] * len(shots)))
        for k, shot in enumerate(shots):
            strip.paste(shot, (0, SIZE[1] * k))
        palette = strip.quantize(colors=255, method=Image.Quantize.FASTOCTREE)
        images = [s.quantize(palette=palette, dither=Image.Dither.NONE) for s in shots]
        out.parent.mkdir(parents=True, exist_ok=True)
        images[0].save(out, save_all=True, append_images=images[1:], duration=[ms for _, ms in VIEWS],
                       loop=0, optimize=True)
    print(f"ok: {out} ({len(images)} frames, {out.stat().st_size // 1024} KB)")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
