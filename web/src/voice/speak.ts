import type { LineId } from "./lines";
import { voiceSettings, type VoiceId } from "./settings";

let current: HTMLAudioElement | null = null;

/**
 * What the guide is doing, for the voice graph. "audio" comes with an
 * analyser when the browser lets us route the clip through Web Audio;
 * "synth" is a browser voice, which exposes no sound data.
 */
export interface Speech {
  state: "idle" | "audio" | "synth";
  analyser?: AnalyserNode;
}
let speech: Speech = { state: "idle" };
const speechListeners = new Set<() => void>();
function setSpeech(s: Speech) {
  speech = s;
  speechListeners.forEach((l) => l());
}
export const speaking = {
  get: () => speech,
  subscribe(l: () => void) {
    speechListeners.add(l);
    return () => speechListeners.delete(l);
  },
};

let ctx: AudioContext | undefined;
/**
 * Routes the clip through an analyser. Only once the AudioContext runs: a
 * suspended context (no click on the page yet) would silence the clip, so
 * then it plays directly and the graph falls back to a gentle animation.
 */
function analyse(audio: HTMLAudioElement): AnalyserNode | undefined {
  if (typeof AudioContext === "undefined") return undefined;
  try {
    ctx ??= new AudioContext();
    if (ctx.state !== "running") {
      void ctx.resume().catch(() => undefined);
      return undefined;
    }
    const source = ctx.createMediaElementSource(audio);
    const analyser = ctx.createAnalyser();
    analyser.fftSize = 64;
    analyser.smoothingTimeConstant = 0.7;
    source.connect(analyser);
    analyser.connect(ctx.destination);
    return analyser;
  } catch {
    return undefined;
  }
}

/** Voices that run on this computer. Remote voices would send text off the machine. */
export function localVoices(): SpeechSynthesisVoice[] {
  if (typeof speechSynthesis === "undefined") return [];
  return speechSynthesis.getVoices().filter((v) => v.localService);
}

// macOS ships joke and effect voices next to the real ones. Picking the first
// English voice alphabetically gives "Albert", which sounds like a robot.
const NOVELTY = new Set(
  [
    "albert", "bad news", "bahh", "bells", "boing", "bubbles", "cellos", "deranged", "fred", "good news",
    "hysterical", "jester", "junior", "organ", "pipe organ", "princess", "ralph", "superstar", "trinoids",
    "whisper", "wobble", "zarvox", "grandma", "grandpa", "rocko", "eddy", "flo", "reed", "sandy", "shelley",
  ],
);

const baseName = (v: SpeechSynthesisVoice) => v.name.replace(/\s*\(.*\)\s*$/, "").trim().toLowerCase();

/** Higher is more natural. Negative means never use it. */
export function voiceScore(v: SpeechSynthesisVoice, language: string): number {
  if (!v.localService) return -1;
  const name = v.name.toLowerCase();
  if (NOVELTY.has(baseName(v)) || /espeak|festival|mbrola/.test(name)) return -1;
  const lang = v.lang.replace("_", "-").toLowerCase();
  const want = language.toLowerCase();
  if (lang.slice(0, 2) !== want.slice(0, 2)) return -1;
  let score = 1;
  if (/premium|neural|natural/.test(name)) score += 100; // downloadable high-quality voices
  else if (/enhanced|siri/.test(name)) score += 60;
  if (lang === want) score += 10;
  if (v.default) score += 2;
  return score;
}

/** The most natural local voice for the page's language, if there is one. */
export function pickVoice(voices: SpeechSynthesisVoice[], language: string): SpeechSynthesisVoice | undefined {
  let best: SpeechSynthesisVoice | undefined;
  let bestScore = 0;
  for (const v of voices) {
    const s = voiceScore(v, language);
    if (s > bestScore) [best, bestScore] = [v, s];
  }
  return best;
}

/** Chrome fills the voice list a moment after the page loads. */
function withVoices(then: (voices: SpeechSynthesisVoice[]) => void) {
  if (typeof speechSynthesis === "undefined") return; // no speech in this browser: text only
  const now = localVoices();
  if (now.length > 0 || typeof speechSynthesis.addEventListener !== "function") return then(now);
  let done = false;
  const go = () => {
    if (done) return;
    done = true;
    speechSynthesis.removeEventListener?.("voiceschanged", go);
    then(localVoices());
  };
  speechSynthesis.addEventListener("voiceschanged", go);
  setTimeout(go, 1500);
}

export function stop(): void {
  current?.pause();
  current = null;
  if (typeof speechSynthesis !== "undefined") speechSynthesis.cancel();
  if (speech.state !== "idle") setSpeech({ state: "idle" });
}

/**
 * Says a line: the recording voice/<character>/<id>.m4a if it exists,
 * otherwise a natural-sounding browser voice that runs locally, otherwise
 * nothing (the text is always on screen anyway).
 */
export function speak(id: LineId, text: string, voice: VoiceId = voiceSettings.get().voice): void {
  stop();
  const audio = new Audio(`./voice/${voice}/${id}.m4a`);
  current = audio;
  const graph = analyse(audio);
  audio.onplaying = () => current === audio && setSpeech({ state: "audio", analyser: graph });
  audio.onended = audio.onpause = () => current === audio && setSpeech({ state: "idle" });
  const fallback = () => {
    if (current !== audio) return;
    current = null;
    withVoices((voices) => {
      if (current !== null) return; // another line started meanwhile
      const voice = pickVoice(voices, navigator.language || "en");
      if (!voice) return; // only robotic voices or none: the text is on screen anyway
      const u = new SpeechSynthesisUtterance(text);
      u.voice = voice;
      u.lang = voice.lang;
      u.rate = 0.95;
      u.onstart = () => setSpeech({ state: "synth" });
      u.onend = u.onerror = () => setSpeech({ state: "idle" });
      speechSynthesis.speak(u);
    });
  };
  audio.addEventListener("error", fallback, { once: true });
  let played: Promise<void> | undefined;
  try {
    played = audio.play();
  } catch {
    fallback();
    return;
  }
  played?.catch((e: unknown) => {
    // Autoplay blocked is not a missing file: stay quiet rather than talk over it.
    if (e instanceof DOMException && e.name === "NotAllowedError") return;
    fallback();
  });
}
