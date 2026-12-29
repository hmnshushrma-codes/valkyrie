import { useEffect, useRef, useSyncExternalStore } from "react";
import { speaking } from "../voice/speak";

const BARS = 18;

/**
 * Bars that move with the guide's voice. With a recording they follow the
 * real sound (Web Audio analyser); with a browser voice they pulse gently.
 * Decorative only: the words are always in the speech bubble.
 */
export function VoiceGraph() {
  const speech = useSyncExternalStore(speaking.subscribe, speaking.get);
  const bars = useRef<(HTMLSpanElement | null)[]>([]);

  useEffect(() => {
    const analyser = speech.analyser;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const set = (level: (i: number) => number) =>
      bars.current.forEach((b, i) => b && (b.style.transform = `scaleY(${Math.max(0.08, Math.min(1, level(i)))})`));
    if (speech.state !== "audio" || !analyser || reduced) {
      set(() => (speech.state === "idle" ? 0.08 : 0.45));
      return;
    }
    const data = new Uint8Array(analyser.frequencyBinCount);
    let frame = 0;
    const draw = () => {
      analyser.getByteFrequencyData(data);
      // Speech lives in the lower bins; spread them across the bars, mirrored from the centre.
      const usable = Math.max(1, Math.floor(data.length * 0.6));
      set((i) => {
        const fromCentre = Math.abs(i - (BARS - 1) / 2) / (BARS / 2);
        const bin = Math.min(usable - 1, Math.floor(fromCentre * usable));
        return ((data[bin] ?? 0) / 255) * 1.25;
      });
      frame = requestAnimationFrame(draw);
    };
    frame = requestAnimationFrame(draw);
    return () => cancelAnimationFrame(frame);
  }, [speech]);

  return (
    <div className={`voice-graph is-${speech.state}${speech.analyser ? " is-live" : ""}`} aria-hidden="true" data-state={speech.state}>
      {Array.from({ length: BARS }, (_, i) => (
        <span key={i} ref={(el) => void (bars.current[i] = el)} style={{ animationDelay: `${(i % 6) * -0.13}s` }} />
      ))}
    </div>
  );
}
