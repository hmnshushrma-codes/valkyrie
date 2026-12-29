import { useEffect } from "react";
import { lines, type LineId, type Mood } from "../voice/lines";
import { useVoiceSettings, voiceSettings } from "../voice/settings";
import { speak, stop } from "../voice/speak";
import { VoiceGraph } from "./VoiceGraph";

function Face({ mood }: { mood: Mood }) {
  // An original, simple character: helmet with small wings, round face.
  const mouth =
    mood === "happy" ? "M40 66 Q50 76 60 66" : mood === "alert" ? "M44 70 Q50 64 56 70" : "M42 68 L58 68";
  const brows = mood === "alert" ? ["M34 46 L44 42", "M66 46 L56 42"] : ["M34 44 L44 44", "M56 44 L66 44"];
  return (
    <svg className={`guide-face mood-${mood}`} viewBox="0 0 100 100" width="72" height="72" aria-hidden="true">
      <circle cx="50" cy="58" r="28" className="face-skin" />
      <path d="M22 50 C22 26 78 26 78 50 L78 44 C78 22 22 22 22 44 Z" className="face-helmet" />
      <path d="M22 40 C10 34 6 24 8 16 C14 26 18 30 24 32 Z" className="face-wing" />
      <path d="M78 40 C90 34 94 24 92 16 C86 26 82 30 76 32 Z" className="face-wing" />
      {brows.map((d) => (
        <path key={d} d={d} className="face-line" />
      ))}
      <circle cx="40" cy="54" r="3.2" className="face-eye" />
      <circle cx="60" cy="54" r="3.2" className="face-eye" />
      <path d={mouth} className="face-line" />
    </svg>
  );
}

/** The guide: a face, a speech bubble with the line's text, a voice graph and a mute toggle. */
export function Guide({ line }: { line: LineId }) {
  const { muted, voice } = useVoiceSettings();
  const l = lines[line];
  useEffect(() => {
    if (!muted) speak(line, l.text, voice);
    return stop;
  }, [line, muted, voice, l.text]);
  const toggle = () => {
    voiceSettings.setMuted(!muted);
    if (!muted) stop();
  };
  return (
    <aside className="guide" aria-label="Guide">
      <Face mood={l.mood} />
      <p className="bubble" role="status" aria-live="polite" data-line={line}>
        {l.text}
      </p>
      {!muted && <VoiceGraph />}
      <button type="button" className="ghost mute" onClick={toggle} aria-pressed={!muted}>
        {muted ? "Voice off" : "Voice on"}
      </button>
    </aside>
  );
}
