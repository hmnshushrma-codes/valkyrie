#!/usr/bin/env python3
"""Turn lines.json into one WAV per line with Orpheus TTS (needs an NVIDIA GPU)."""
import argparse
import json
import os
import re
import wave
from pathlib import Path

HERE = Path(__file__).resolve().parent
DEFAULT_LINES = HERE / "lines.json"
# The web UI plays web/public/voice/<id>.wav when the file exists.
DEFAULT_OUT = HERE.parent.parent / "web" / "public" / "voice"

MODEL = "canopylabs/orpheus-tts-0.1-finetune-prod"
TAGS = {"laugh", "chuckle", "sigh", "cough", "sniffle", "groan", "yawn", "gasp"}
# Orpheus has no mood setting. Tags and wording carry the emotion;
# temperature only changes how lively the delivery is.
MOODS = {"happy": 0.7, "calm": 0.4, "alert": 0.55}


def load_lines(path):
    lines = json.loads(Path(path).read_text(encoding="utf-8"))
    seen = set()
    for line in lines:
        name, mood, text = line["id"], line["mood"], line["text"]
        if not re.fullmatch(r"[a-z0-9_]+", name) or name in seen:
            raise SystemExit(f"bad or repeated id: {name!r}")
        seen.add(name)
        if mood not in MOODS:
            raise SystemExit(f"{name}: unknown mood {mood!r}")
        unknown = set(re.findall(r"<(.*?)>", text)) - TAGS
        if unknown:
            raise SystemExit(f"{name}: unknown tags {sorted(unknown)}")
    return lines


def save_wav(path, chunks):
    tmp = path.with_suffix(".part")
    frames = 0
    with wave.open(str(tmp), "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(24000)
        for chunk in chunks:
            wf.writeframes(chunk)
            frames += len(chunk) // 2
    if not frames:
        tmp.unlink()
        raise SystemExit(f"{path.name}: the model returned no audio")
    os.replace(tmp, path)
    return frames / 24000


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--lines", default=str(DEFAULT_LINES))
    ap.add_argument("--out", default=str(DEFAULT_OUT))
    ap.add_argument("--voice", default="tara", help="tara, leah, jess, mia, zoe, leo, dan, zac")
    ap.add_argument("--only", nargs="*", help="ids to generate")
    ap.add_argument("--force", action="store_true", help="redo existing files")
    ap.add_argument("--dry-run", action="store_true", help="check lines, load no model")
    args = ap.parse_args()

    lines = load_lines(args.lines)
    if args.only:
        lines = [l for l in lines if l["id"] in args.only]
    out = Path(args.out)
    todo = [l for l in lines if args.force or not (out / f"{l['id']}.wav").exists()]

    if args.dry_run:
        for l in todo:
            print(f"{l['id']:12} {l['mood']:6} {l['text']}")
        return
    if not todo:
        print("Nothing to do. Use --force to redo.")
        return

    from orpheus_tts import OrpheusModel

    out.mkdir(parents=True, exist_ok=True)
    model = OrpheusModel(model_name=MODEL, max_model_len=2048)
    for l in todo:
        chunks = model.generate_speech(
            prompt=l["text"],
            voice=args.voice,
            temperature=MOODS[l["mood"]],
            top_p=0.9,
            repetition_penalty=1.1,
        )
        seconds = save_wav(out / f"{l['id']}.wav", chunks)
        print(f"{l['id']}.wav  {seconds:.1f}s")


if __name__ == "__main__":
    main()