#!/usr/bin/env python3
"""Turn lines.json into one WAV per line with Orpheus TTS.

Two ways to run the same model, recorded once by a maintainer, not at runtime:
  --engine vllm  NVIDIA GPU:    pip install orpheus-speech
  --engine mlx   Apple Silicon: pip install mlx-audio  (Python 3.10-3.13)
  make_voice.py all             records every voice, then finishes the clips
The clips go in web/public/voice/<voice>/ and are embedded in the binary. The app plays
them first, and falls back to a local browser voice only if one is missing.
"""
import argparse
import json
import os
import re
import subprocess
import sys
import wave
from pathlib import Path

HERE = Path(__file__).resolve().parent
DEFAULT_LINES = HERE / "lines.json"
# Raw takes (git-ignored), then the finished clips the web UI plays:
# web/public/voice/<voice>/<id>.m4a
DEFAULT_RAW = HERE / "raw"
DEFAULT_OUT = HERE.parent.parent / "web" / "public" / "voice"
VOICES = ["tara", "leah", "jess", "mia", "zoe", "leo", "dan", "zac"]

# Orpheus leaves long silences: up to 2 s before the first word and between
# phrases. Trim the ends, shorten any gap over 0.3 s to 0.25 s, and bring every
# clip to the same loudness so voices can be swapped without volume jumps.
TRIM = (
    "silenceremove=start_periods=1:start_threshold=-45dB:start_silence=0.05,"
    "silenceremove=stop_periods=-1:stop_duration=0.3:stop_threshold=-45dB:stop_silence=0.25,"
    "areverse,silenceremove=start_periods=1:start_threshold=-45dB:start_silence=0.1,areverse"
)
NORM = "loudnorm=I=-18:TP=-1.5:LRA=11,aresample=24000"
FINISH = f"[0:a]{TRIM},{NORM}"


def pitch(factor, tempo=1.0):
    """Shifts pitch by factor; tempo is the final speed (1.0 = unchanged)."""
    return f"asetrate={round(24000 * factor)},aresample=24000,atempo={tempo / factor:.4f}"


MONO = "aformat=sample_rates=24000:channel_layouts=mono"


def gap(seconds):
    return f"anullsrc=r=24000:cl=mono:d={seconds}"


def chirp(a, b, d):
    """An original sci-fi chirp: a tone gliding from a Hz to b Hz over d seconds."""
    return (f"aevalsrc='0.22*sin(2*PI*({a}*t+({b}-{a})*t*t/(2*{d})))':s=24000:d={d},"
            f"afade=t=out:st={d * 0.7:.3f}:d={d * 0.3:.3f},{MONO}")


# Extra sounds recorded with a base voice, for characters that use them.
# name: (voice, Orpheus text, temperature). Saved as raw/<voice>/<name>.wav.
EXTRAS = {
    "_hello": ("mia", "Ooh! <chuckle> Heehee!", 0.8),
    "_bye": ("mia", "<laugh> Wheee!", 0.8),
}

# Original characters made by processing a recorded voice. They are not
# modelled on any existing character.
# name: (base voice, extra inputs after the line, ffmpeg filter_complex)
STYLES = {
    # Robot: generated chirps and whistles around a heavy ring-modulated,
    # crunchy, buzzing voice.
    "bolt": ("leo", [], f"[0:a]{TRIM},{MONO},{pitch(0.95)},asplit[v][dry];"
             "sine=f=70:r=24000[m];[v][m]amultiply[ring];"
             "[ring][dry]amix=inputs=2:weights=0.75 0.3:normalize=0,acrusher=bits=8:mix=0.35,"
             "tremolo=f=28:d=0.35,aecho=0.8:0.85:6|10:0.4|0.3,highpass=f=200[voice];"
             f"{chirp(900, 2400, 0.09)}[c1];{gap(0.03)}[g1];{chirp(2600, 1400, 0.07)}[c2];{gap(0.03)}[g2];"
             f"{chirp(1200, 3200, 0.12)}[c3];{gap(0.15)}[g3];{gap(0.12)}[g4];{chirp(2800, 700, 0.22)}[c4];"
             f"{gap(0.04)}[g5];{chirp(1800, 2300, 0.05)}[c5];"
             f"[c1][g1][c2][g2][c3][g3][voice][g4][c4][g5][c5]concat=n=11:v=0:a=1,{NORM}"),
    # Cartoon: brighter and a little quicker.
    "pip": ("jess", [], f"[0:a]{TRIM},{pitch(1.26, 1.03)},{NORM}"),
    # Tiny helper: a giggly hello, a small fast voice, a happy whee.
    "squeak": ("mia", ["_hello", "_bye"],
               f"[1:a]{TRIM},{MONO},{pitch(1.9, 1.25)},atrim=duration=1.1,afade=t=out:st=0.85:d=0.25,volume=0.8[h];"
               f"[0:a]{TRIM},{MONO},{pitch(1.8, 1.18)}[v];"
               f"[2:a]{TRIM},{MONO},{pitch(1.95, 1.25)},atrim=duration=0.8,afade=t=out:st=0.5:d=0.3,volume=0.8[b];"
               f"{gap(0.08)}[g1];{gap(0.08)}[g2];[h][g1][v][g2][b]concat=n=5:v=0:a=1,{NORM}"),
    # Giant: deep, slower, in a big hall.
    "grom": ("dan", [], f"[0:a]{TRIM},{pitch(0.84, 0.96)},lowpass=f=6000,aecho=0.8:0.7:60|120:0.22|0.12,{NORM}"),
    # Old radio: narrow band, compressed, a little crackle and wobble.
    "sparks": ("zac", [], f"[0:a]{TRIM},highpass=f=350,lowpass=f=3200,acompressor=threshold=-20dB:ratio=6,"
               "acrusher=bits=10:mix=0.25,vibrato=f=6:d=0.05[v];anoisesrc=c=pink:r=24000:a=0.012[n];"
               f"[v][n]amix=inputs=2:duration=first:normalize=0,{NORM}"),
    # Ship's computer: a soft two-note console chime, then a cool, clean, doubled voice.
    "nova": ("tara", [], "sine=f=880:r=24000:d=0.35,volume=0.18,afade=t=out:st=0.05:d=0.3[n1];"
             "sine=f=1318.5:r=24000:d=0.5,volume=0.16,afade=t=out:st=0.05:d=0.45,adelay=110[n2];"
             f"[n1][n2]amix=inputs=2:duration=longest:normalize=0,{MONO}[chime];{gap(0.12)}[g];"
             f"[0:a]{TRIM},{MONO},{pitch(0.93, 0.97)},highpass=f=160,lowpass=f=7000,"
             "acompressor=threshold=-22dB:ratio=4,chorus=0.7:0.9:25|38:0.3|0.25:0.3|0.4:2|1.6,"
             f"aecho=0.8:0.5:90|200:0.15|0.08[v];[chime][g][v]concat=n=3:v=0:a=1,{NORM}"),
}

MODEL = "canopylabs/orpheus-tts-0.1-finetune-prod"
MLX_MODEL = "mlx-community/orpheus-3b-0.1-ft-8bit"  # same model, 8-bit for Apple Silicon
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


def record(lines, raw, voices, engine, force):
    todo = [(v, l) for v in voices for l in lines if force or not (raw / v / f"{l['id']}.wav").exists()]
    extras = [n for n, (v, _, _) in EXTRAS.items() if v in voices and (force or not (raw / v / f"{n}.wav").exists())]
    if not todo and not extras:
        print("Nothing to record. Use --force to redo.")
        return
    if engine == "mlx":
        import numpy as np
        from mlx_audio.tts.utils import load_model

        model = load_model(MLX_MODEL)

        def speak(text, voice, temperature):
            for r in model.generate(text=text, voice=voice, temperature=temperature, top_p=0.9):
                a = np.clip(np.asarray(r.audio, dtype=np.float32), -1.0, 1.0)
                yield (a * 32767).astype("<i2").tobytes()
    else:
        from orpheus_tts import OrpheusModel

        model = OrpheusModel(model_name=MODEL, max_model_len=2048)

        def speak(text, voice, temperature):
            return model.generate_speech(prompt=text, voice=voice, temperature=temperature, top_p=0.9, repetition_penalty=1.1)

    for v, l in todo:
        (raw / v).mkdir(parents=True, exist_ok=True)
        seconds = save_wav(raw / v / f"{l['id']}.wav", speak(l["text"], v, MOODS[l["mood"]]))
        print(f"{v}/{l['id']}.wav  {seconds:.1f}s", flush=True)
    for name, (v, text, temperature) in EXTRAS.items():
        if v in voices and (force or not (raw / v / f"{name}.wav").exists()):
            (raw / v).mkdir(parents=True, exist_ok=True)
            seconds = save_wav(raw / v / f"{name}.wav", speak(text, v, temperature))
            print(f"{v}/{name}.wav  {seconds:.1f}s", flush=True)


def finish(lines, raw, out, voices):
    """Tightens pauses, evens loudness, applies character effects, encodes AAC."""
    for v in voices:
        base, extras, graph = STYLES.get(v, (v, [], FINISH))
        (out / v).mkdir(parents=True, exist_ok=True)
        for l in lines:
            src, dst = raw / base / f"{l['id']}.wav", out / v / f"{l['id']}.m4a"
            if not src.exists():
                raise SystemExit(f"missing {src}; record it first")
            inputs = []
            for x in extras:
                inputs += ["-i", str(raw / EXTRAS[x][0] / f"{x}.wav")]
            tmp = dst.with_suffix(".part.m4a")
            subprocess.run(
                ["ffmpeg", "-v", "error", "-y", "-i", str(src), *inputs, "-filter_complex", graph, "-ar", "24000", "-ac", "1",
                 "-c:a", "aac", "-b:a", "64k", "-map_metadata", "-1", "-fflags", "+bitexact",
                 "-flags:a", "+bitexact", str(tmp)],
                check=True,
            )
            os.replace(tmp, dst)
            print(f"{v}/{l['id']}.m4a")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("step", choices=["record", "finish", "all", "check"], help="check: validate lines.json only")
    ap.add_argument("--lines", default=str(DEFAULT_LINES))
    ap.add_argument("--raw", default=str(DEFAULT_RAW))
    ap.add_argument("--out", default=str(DEFAULT_OUT))
    ap.add_argument("--voices", default="all", help="comma-separated, or all: " + ", ".join(VOICES + list(STYLES)))
    ap.add_argument("--only", nargs="*", help="line ids")
    ap.add_argument("--force", action="store_true", help="record again even if a take exists")
    ap.add_argument("--engine", choices=["vllm", "mlx"], default="mlx" if sys.platform == "darwin" else "vllm")
    args = ap.parse_args()

    lines = load_lines(args.lines)
    if args.only:
        lines = [l for l in lines if l["id"] in args.only]
    every = VOICES + list(STYLES)
    voices = every if args.voices == "all" else args.voices.split(",")
    for v in voices:
        if v not in every:
            raise SystemExit(f"unknown voice {v!r}; choose from {', '.join(every)}")
    # Recording needs real voices; styled characters are made from them.
    recorded = sorted({STYLES[v][0] if v in STYLES else v for v in voices})
    if args.step == "check":
        for l in lines:
            print(f"{l['id']:12} {l['mood']:6} {l['text']}")
        return
    if args.step in ("record", "all"):
        record(lines, Path(args.raw), recorded, args.engine, args.force)
    if args.step in ("finish", "all"):
        finish(lines, Path(args.raw), Path(args.out), voices)


if __name__ == "__main__":
    main()
