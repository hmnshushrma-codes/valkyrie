import { useSyncExternalStore } from "react";

/**
 * The guide's voices, recorded in web/public/voice/<id>/. Natural voices are
 * Orpheus recordings; characters are original effects applied to them by
 * tools/voice/make_voice.py, not modelled on any existing character.
 */
export const VOICES = [
  { id: "tara", name: "Tara", kind: "natural" },
  { id: "leah", name: "Leah", kind: "natural" },
  { id: "jess", name: "Jess", kind: "natural" },
  { id: "mia", name: "Mia", kind: "natural" },
  { id: "zoe", name: "Zoe", kind: "natural" },
  { id: "leo", name: "Leo", kind: "natural" },
  { id: "dan", name: "Dan", kind: "natural" },
  { id: "zac", name: "Zac", kind: "natural" },
  { id: "bolt", name: "Bolt", kind: "character", note: "Robot" },
  { id: "pip", name: "Pip", kind: "character", note: "Cartoon" },
  { id: "squeak", name: "Squeak", kind: "character", note: "Tiny helper" },
  { id: "grom", name: "Grom", kind: "character", note: "Giant" },
  { id: "sparks", name: "Sparks", kind: "character", note: "Old radio" },
  { id: "nova", name: "Nova", kind: "character", note: "Ship's AI" },
] as const satisfies readonly { id: string; name: string; kind: "natural" | "character"; note?: string }[];
export type VoiceId = (typeof VOICES)[number]["id"];
export const DEFAULT_VOICE: VoiceId = "tara";

const VOICE_KEY = "valkyrie.voice";
const MUTE_KEY = "valkyrie.muted";

export interface VoiceSettings {
  voice: VoiceId;
  muted: boolean;
}

const isVoice = (v: string | null): v is VoiceId => VOICES.some((x) => x.id === v);

function read(): VoiceSettings {
  const v = localStorage.getItem(VOICE_KEY);
  return { voice: isVoice(v) ? v : DEFAULT_VOICE, muted: localStorage.getItem(MUTE_KEY) === "1" };
}

let current = read();
const listeners = new Set<() => void>();
const emit = () => {
  current = read();
  listeners.forEach((l) => l());
};

export const voiceSettings = {
  get: (): VoiceSettings => current,
  subscribe(l: () => void) {
    listeners.add(l);
    return () => listeners.delete(l);
  },
  setVoice(v: VoiceId) {
    localStorage.setItem(VOICE_KEY, v);
    emit();
  },
  setMuted(m: boolean) {
    localStorage.setItem(MUTE_KEY, m ? "1" : "0");
    emit();
  },
  /** Re-reads storage (tests, or another tab). */
  reload: emit,
};

if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => {
    if (e.key === VOICE_KEY || e.key === MUTE_KEY) emit();
  });
}

export function useVoiceSettings(): VoiceSettings {
  return useSyncExternalStore(voiceSettings.subscribe, voiceSettings.get);
}
