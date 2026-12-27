import type { LineId } from "./lines";

let current: HTMLAudioElement | null = null;

/** Voices that run on this computer. Remote voices would send text off the machine. */
export function localVoices(): SpeechSynthesisVoice[] {
  if (typeof speechSynthesis === "undefined") return [];
  return speechSynthesis.getVoices().filter((v) => v.localService);
}

export function stop(): void {
  current?.pause();
  current = null;
  if (typeof speechSynthesis !== "undefined") speechSynthesis.cancel();
}

/**
 * Says a line: the recorded file /voice/<id>.wav if it exists, otherwise a
 * browser voice that runs locally, otherwise nothing (the text is always
 * on screen anyway).
 */
export function speak(id: LineId, text: string): void {
  stop();
  const audio = new Audio(`./voice/${id}.wav`);
  current = audio;
  const fallback = () => {
    if (current !== audio) return;
    current = null;
    const voices = localVoices();
    const voice = voices.find((v) => v.lang.startsWith(navigator.language.slice(0, 2))) ?? voices[0];
    if (!voice) return;
    const u = new SpeechSynthesisUtterance(text);
    u.voice = voice;
    speechSynthesis.speak(u);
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
