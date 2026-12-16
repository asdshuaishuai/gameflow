#!/usr/bin/env python3
"""Generate a character/pose still with Nano Banana on OpenRouter.

    python3 gen_still.py "a boxer, side view ..." out.jpg
    python3 gen_still.py "$(cat pose.txt)" ko.jpg --ref idle.jpg --aspect 3:4
    python3 gen_still.py --batch shots.json --outdir probes/

--ref attaches reference images (style/identity); repeat for several. Batch mode
takes [{"name": ..., "prompt": ..., "refs": [...]}, ...] and runs in parallel,
which is how you probe many styles at once for the price of a coffee.

Reads OPENROUTER_API_KEY. ~$0.07/image. Nano Banana returns JPEG bytes even when
you ask for PNG, so the extension is chosen by sniffing the magic bytes.
"""
import argparse, base64, json, os, sys, urllib.request
from concurrent.futures import ThreadPoolExecutor, as_completed

API = "https://openrouter.ai/api/v1/chat/completions"
MODEL = "google/gemini-3.1-flash-image"


def durl(path):
    raw = open(path, "rb").read()
    mime = "image/jpeg" if raw[:3] == b"\xff\xd8\xff" else "image/png"
    return f"data:{mime};base64," + base64.b64encode(raw).decode()


def generate(prompt, refs, aspect, key):
    content = [{"type": "text", "text": prompt}]
    for r in refs or []:
        content.append({"type": "image_url", "image_url": {"url": durl(r)}})
    body = json.dumps({
        "model": MODEL, "modalities": ["image", "text"],
        "image_config": {"aspect_ratio": aspect},
        "messages": [{"role": "user", "content": content}],
    }).encode()
    req = urllib.request.Request(API, data=body, headers={
        "Authorization": f"Bearer {key}", "Content-Type": "application/json"})
    last = None
    for _ in range(3):
        try:
            with urllib.request.urlopen(req, timeout=180) as r:
                resp = json.load(r)
            url = resp["choices"][0]["message"]["images"][0]["image_url"]["url"]
            return base64.b64decode(url.split(",", 1)[1])
        except Exception as e:
            last = e
    raise RuntimeError(f"generation failed: {last}")


def save(data, path):
    root, ext = os.path.splitext(path)
    if not ext:
        ext = ".jpg" if data[:3] == b"\xff\xd8\xff" else ".png"
    path = root + ext
    open(path, "wb").write(data)
    return path


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("prompt", nargs="?")
    ap.add_argument("out", nargs="?")
    ap.add_argument("--ref", action="append", default=[])
    ap.add_argument("--aspect", default="3:4")
    ap.add_argument("--batch", help="JSON list of {name, prompt, refs}")
    ap.add_argument("--outdir", default=".")
    args = ap.parse_args()
    key = os.environ.get("OPENROUTER_API_KEY")
    if not key:
        raise SystemExit("OPENROUTER_API_KEY not set")

    if args.batch:
        shots = json.load(open(args.batch))
        os.makedirs(args.outdir, exist_ok=True)
        fails = []
        with ThreadPoolExecutor(max_workers=6) as ex:
            futs = {ex.submit(generate, s["prompt"], s.get("refs"),
                              s.get("aspect", args.aspect), key): s["name"] for s in shots}
            for fut in as_completed(futs):
                name = futs[fut]
                try:
                    p = save(fut.result(), os.path.join(args.outdir, name))
                    print(f"OK   {name} -> {p}")
                except Exception as e:
                    print(f"FAIL {name}: {e}")
                    fails.append(name)
        sys.exit(1 if fails else 0)

    if not (args.prompt and args.out):
        raise SystemExit("need PROMPT and OUT, or --batch")
    print("wrote", save(generate(args.prompt, args.ref, args.aspect, key), args.out))


if __name__ == "__main__":
    main()
