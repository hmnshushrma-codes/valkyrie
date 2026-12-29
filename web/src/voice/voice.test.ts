import { afterEach, describe, expect, it, vi } from "vitest";
import { lines, stripTags } from "./lines";
import { localVoices, pickVoice, speak } from "./speak";

describe("voice lines", () => {
  it("strips performance tags", () => {
    expect(stripTags("<chuckle> Welcome! Show me <laugh>  where.")).toBe("Welcome! Show me where.");
    expect(lines.welcome.text).not.toMatch(/[<>]/);
    expect(Object.keys(lines).sort()).toEqual(["copying", "done", "drive_lost", "memory", "review", "rules", "welcome"]);
  });
});

function fakeSpeech(voices: Partial<SpeechSynthesisVoice>[]) {
  const spoken: SpeechSynthesisUtterance[] = [];
  vi.stubGlobal("speechSynthesis", {
    getVoices: () => voices,
    speak: (u: SpeechSynthesisUtterance) => spoken.push(u),
    cancel: () => undefined,
  });
  vi.stubGlobal(
    "SpeechSynthesisUtterance",
    class {
      voice: unknown = null;
      constructor(public text: string) {}
    },
  );
  // No recorded file: the audio element fails to load.
  vi.stubGlobal(
    "Audio",
    class {
      private l: (() => void) | null = null;
      constructor(public src: string) {}
      addEventListener(_: string, f: () => void) {
        this.l = f;
      }
      play() {
        setTimeout(() => this.l?.(), 0);
        return Promise.resolve();
      }
      pause() {}
    },
  );
  return spoken;
}

describe("speech", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("uses only voices that run on this computer", async () => {
    const spoken = fakeSpeech([
      { name: "Cloud", lang: "en-US", localService: false },
      { name: "Local", lang: "en-US", localService: true },
    ]);
    expect(localVoices().map((v) => v.name)).toEqual(["Local"]);
    speak("welcome", "Hello");
    await new Promise((r) => setTimeout(r, 5));
    expect(spoken).toHaveLength(1);
    expect((spoken[0]!.voice as SpeechSynthesisVoice).name).toBe("Local");
  });

  it("stays silent when there is no local voice", async () => {
    const spoken = fakeSpeech([{ name: "Cloud", lang: "en-US", localService: false }]);
    speak("welcome", "Hello");
    await new Promise((r) => setTimeout(r, 5));
    expect(spoken).toHaveLength(0);
  });

  it("tries the recorded file first", () => {
    fakeSpeech([]);
    const created: string[] = [];
    const A = globalThis.Audio as unknown as new (s: string) => object;
    vi.stubGlobal(
      "Audio",
      class extends (A as new (s: string) => { play(): Promise<void> }) {
        constructor(s: string) {
          super(s);
          created.push(s);
        }
      },
    );
    speak("done", "All done");
    expect(created).toEqual(["./voice/tara/done.m4a"]);
  });

  it("never picks a novelty voice, and prefers natural ones", () => {
    const v = (name: string, lang = "en-US", extra: Partial<SpeechSynthesisVoice> = {}) =>
      ({ name, lang, localService: true, default: false, voiceURI: name, ...extra }) as SpeechSynthesisVoice;
    const mac = [v("Albert"), v("Bad News"), v("Bubbles"), v("Daniel", "en-GB"), v("Eddy (English (US))"), v("Samantha"), v("Zarvox")];
    expect(pickVoice(mac, "en-US")?.name).toBe("Samantha");
    expect(pickVoice(mac, "en-GB")?.name).toBe("Daniel");
    expect(pickVoice([...mac, v("Ava (Premium)")], "en-GB")?.name).toBe("Ava (Premium)");
    expect(pickVoice([...mac, v("Karen (Enhanced)", "en-AU")], "en-US")?.name).toBe("Karen (Enhanced)");
    expect(pickVoice([v("Albert"), v("Zarvox"), v("eSpeak English")], "en-US")).toBeUndefined();
    expect(pickVoice([v("Samantha"), v("Amélie", "fr-CA")], "fr-FR")?.name).toBe("Amélie");
    expect(pickVoice([v("Cloud", "en-US", { localService: false })], "en-US")).toBeUndefined();
  });

  it("waits for the voice list when the browser loads it late", async () => {
    let voices: Partial<SpeechSynthesisVoice>[] = [];
    const spoken = fakeSpeech([]);
    const listeners: (() => void)[] = [];
    const synth = globalThis.speechSynthesis as unknown as Record<string, unknown>;
    synth.getVoices = () => voices;
    synth.addEventListener = (_: string, f: () => void) => listeners.push(f);
    synth.removeEventListener = () => undefined;
    speak("welcome", "Hello");
    await new Promise((r) => setTimeout(r, 5));
    expect(spoken).toHaveLength(0);
    voices = [{ name: "Albert", lang: "en-US", localService: true }, { name: "Samantha", lang: "en-US", localService: true }];
    listeners.forEach((f) => f());
    expect((spoken[0]!.voice as SpeechSynthesisVoice).name).toBe("Samantha");
  });
});
