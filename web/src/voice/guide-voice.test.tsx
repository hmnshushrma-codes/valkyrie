// Voice: recorded file, then a local browser voice, then text only; and mute.
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Guide } from "../components/Guide";
import { voiceSettings } from "./settings";
import { speak } from "./speak";

type AudioMode = "plays" | "missing" | "blocked" | "throws";

/** A fake <audio>: plays, fails to load (no file), or is blocked by autoplay rules. */
function fakeVoice(mode: AudioMode, voices: Partial<SpeechSynthesisVoice>[] = []) {
  const audio = { created: [] as string[], played: [] as string[], paused: 0 };
  const speech = { spoken: [] as { text: string; voice: string }[], cancelled: 0 };
  vi.stubGlobal(
    "Audio",
    class {
      private onError: (() => void) | null = null;
      constructor(public src: string) {
        audio.created.push(src);
      }
      addEventListener(_: string, f: () => void) {
        this.onError = f;
      }
      play() {
        if (mode === "throws") throw new Error("not supported");
        if (mode === "blocked") return Promise.reject(new DOMException("autoplay", "NotAllowedError"));
        if (mode === "missing") {
          setTimeout(() => this.onError?.(), 0);
          return Promise.resolve();
        }
        audio.played.push(this.src);
        return Promise.resolve();
      }
      pause() {
        audio.paused++;
      }
    },
  );
  vi.stubGlobal("speechSynthesis", {
    getVoices: () => voices,
    speak: (u: { text: string; voice: SpeechSynthesisVoice }) => speech.spoken.push({ text: u.text, voice: u.voice.name }),
    cancel: () => speech.cancelled++,
  });
  vi.stubGlobal(
    "SpeechSynthesisUtterance",
    class {
      voice: unknown = null;
      constructor(public text: string) {}
    },
  );
  return { audio, speech };
}
const tick = () => act(() => new Promise((r) => setTimeout(r, 5)));
const local = { name: "Local", lang: "en-US", localService: true };
const cloud = { name: "Cloud", lang: "en-US", localService: false };

beforeEach(() => vi.stubGlobal("navigator", { ...navigator, language: "en-GB" }));
afterEach(() => vi.unstubAllGlobals());

describe("voice fallback", () => {
  it("plays the recorded file when it exists, and does not also speak", async () => {
    const { audio, speech } = fakeVoice("plays", [local]);
    speak("done", "All done");
    await tick();
    expect(audio.played).toEqual(["./voice/tara/done.m4a"]);
    expect(speech.spoken).toEqual([]);
  });
  it("falls back to a local browser voice when the file is missing", async () => {
    const { speech } = fakeVoice("missing", [cloud, local]);
    speak("done", "All done");
    await tick();
    expect(speech.spoken).toEqual([{ text: "All done", voice: "Local" }]);
  });
  it("prefers a local voice in the page's language", async () => {
    const { speech } = fakeVoice("missing", [{ name: "Local FR", lang: "fr-FR", localService: true }, { name: "Local EN", lang: "en-AU", localService: true }]);
    speak("done", "All done");
    await tick();
    expect(speech.spoken[0]!.voice).toBe("Local EN");
  });
  it("never uses a remote voice: text only when no local voice exists", async () => {
    const { speech } = fakeVoice("missing", [cloud]);
    speak("done", "All done");
    await tick();
    expect(speech.spoken).toEqual([]);
  });
  it("text only when the browser has no speech at all", async () => {
    fakeVoice("missing");
    vi.stubGlobal("speechSynthesis", undefined);
    expect(() => speak("done", "All done")).not.toThrow();
    await tick();
  });
  it("stays quiet when autoplay is blocked, instead of switching voices", async () => {
    const { speech } = fakeVoice("blocked", [local]);
    speak("done", "All done");
    await tick();
    expect(speech.spoken).toEqual([]);
  });
  it("falls back when audio playback is not supported", async () => {
    const { speech } = fakeVoice("throws", [local]);
    speak("done", "All done");
    await tick();
    expect(speech.spoken).toHaveLength(1);
  });
});

describe("Guide mute", () => {
  it("speaks the line when the voice is on, and always shows the text", async () => {
    const { audio } = fakeVoice("plays");
    render(<Guide line="welcome" />);
    await tick();
    expect(audio.played).toEqual(["./voice/tara/welcome.m4a"]);
    expect(screen.getByRole("status")).toHaveTextContent("Welcome!");
  });
  it("says nothing when muted, but still shows the text", async () => {
    localStorage.setItem("valkyrie.muted", "1");
    voiceSettings.reload();
    const { audio, speech } = fakeVoice("missing", [local]);
    render(<Guide line="welcome" />);
    await tick();
    expect(audio.created).toEqual([]);
    expect(speech.spoken).toEqual([]);
    expect(screen.getByRole("status")).toHaveTextContent("Welcome!");
    expect(screen.getByRole("button", { name: "Voice off" })).toHaveAttribute("aria-pressed", "false");
  });
  it("muting stops speech that is playing and is remembered", async () => {
    const { audio, speech } = fakeVoice("plays");
    const { unmount } = render(<Guide line="review" />);
    await tick();
    const cancelledBefore = speech.cancelled;
    await userEvent.click(screen.getByRole("button", { name: "Voice on" }));
    expect(audio.paused).toBeGreaterThan(0);
    expect(speech.cancelled).toBeGreaterThan(cancelledBefore);
    expect(localStorage.getItem("valkyrie.muted")).toBe("1");
    unmount();
    // A new page load stays muted.
    const before = audio.created.length;
    render(<Guide line="done" />);
    await tick();
    expect(audio.created.length).toBe(before);
  });
  it("unmuting speaks the current line", async () => {
    localStorage.setItem("valkyrie.muted", "1");
    voiceSettings.reload();
    const { audio } = fakeVoice("plays");
    render(<Guide line="memory" />);
    await userEvent.click(screen.getByRole("button", { name: "Voice off" }));
    await tick();
    expect(audio.played).toEqual(["./voice/tara/memory.m4a"]);
    expect(localStorage.getItem("valkyrie.muted")).toBe("0");
  });
  it("a new line replaces the one playing", async () => {
    const { audio } = fakeVoice("plays");
    const { rerender } = render(<Guide line="rules" />);
    await tick();
    rerender(<Guide line="review" />);
    await tick();
    expect(audio.played).toEqual(["./voice/tara/rules.m4a", "./voice/tara/review.m4a"]);
    expect(audio.paused).toBeGreaterThan(0);
  });
});
