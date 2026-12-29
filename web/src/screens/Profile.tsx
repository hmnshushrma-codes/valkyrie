import { lines } from "../voice/lines";
import { useVoiceSettings, VOICES, voiceSettings, type VoiceId } from "../voice/settings";
import { speak } from "../voice/speak";

/** Personal settings. Kept in this browser only; nothing is sent to the server. */
export function Profile() {
  const { voice, muted } = useVoiceSettings();
  const sample = (v: VoiceId) => speak("welcome", lines.welcome.text, v);
  const choose = (v: VoiceId) => {
    voiceSettings.setVoice(v);
    if (!muted) sample(v);
  };
  return (
    <section aria-labelledby="profile-title">
      <h2 id="profile-title">Profile</h2>
      <p className="muted">These settings are saved in this browser only.</p>

      {(
        [
          ["natural", "Guide voice"],
          ["character", "Characters"],
        ] as const
      ).map(([kind, legend]) => (
        <fieldset className="voices" key={kind}>
          <legend>{legend}</legend>
          {VOICES.filter((v) => v.kind === kind).map((v) => (
            <div className="voice-card" key={v.id}>
              <label>
                <input type="radio" name="voice" value={v.id} checked={voice === v.id} onChange={() => choose(v.id)} />
                <span>
                  {v.name}
                  {"note" in v && <> <span className="voice-note">{v.note}</span></>}
                </span>
              </label>
              <button type="button" className="ghost" aria-label={`Play a sample of ${v.name}`} onClick={() => sample(v.id)}>
                ▶ Sample
              </button>
            </div>
          ))}
        </fieldset>
      ))}

      <label className="switch">
        <input type="checkbox" checked={!muted} onChange={(e) => voiceSettings.setMuted(!e.target.checked)} />
        The guide speaks aloud
      </label>
    </section>
  );
}
