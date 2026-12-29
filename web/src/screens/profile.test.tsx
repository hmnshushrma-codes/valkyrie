import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Guide } from "../components/Guide";
import { VoiceGraph } from "../components/VoiceGraph";
import { voiceSettings, VOICES } from "../voice/settings";
import { speak, stop } from "../voice/speak";
import { Profile } from "./Profile";

/** Fake <audio>: records what plays, and lets a test fire playing/ended. */
let played: FakeAudio[] = [];
class FakeAudio {
  onplaying: (() => void) | null = null;
  onended: (() => void) | null = null;
  onpause: (() => void) | null = null;
  constructor(public src: string) {}
  addEventListener() {}
  play() {
    played.push(this);
    return Promise.resolve();
  }
  pause() {
    this.onpause?.();
  }
}

beforeEach(() => {
  played = [];
  vi.stubGlobal("Audio", FakeAudio);
  vi.stubGlobal("speechSynthesis", { getVoices: () => [], speak: vi.fn(), cancel: vi.fn() });
});
afterEach(() => {
  stop();
  vi.unstubAllGlobals();
});

describe("Profile", () => {
  it("lists every voice character, with Tara chosen by default", () => {
    render(<Profile />);
    expect(screen.getByRole("heading", { name: "Profile" })).toBeInTheDocument();
    const group = screen.getByRole("group", { name: "Guide voice" });
    for (const v of VOICES.filter((x) => x.kind === "natural")) expect(screen.getByRole("radio", { name: v.name })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Tara" })).toBeChecked();
    expect(group.querySelectorAll("input[type=radio]")).toHaveLength(8);
    const characters = screen.getByRole("group", { name: "Characters" });
    for (const [name, note] of [["Bolt", "Robot"], ["Pip", "Cartoon"], ["Squeak", "Tiny helper"], ["Grom", "Giant"], ["Sparks", "Old radio"], ["Nova", "Ship's AI"]])
      expect(characters).toContainElement(screen.getByRole("radio", { name: `${name} ${note}` }));
  });

  it("a character is chosen like any voice, and only one voice is selected", async () => {
    render(<Profile />);
    await userEvent.click(screen.getByRole("radio", { name: /^Bolt/ }));
    expect(played.at(-1)?.src).toBe("./voice/bolt/welcome.m4a");
    expect(screen.getAllByRole("radio", { checked: true })).toHaveLength(1);
  });

  it("choosing a voice saves it and plays a sample in that voice", async () => {
    render(<Profile />);
    await userEvent.click(screen.getByRole("radio", { name: "Leo" }));
    expect(localStorage.getItem("valkyrie.voice")).toBe("leo");
    expect(screen.getByRole("radio", { name: "Leo" })).toBeChecked();
    expect(played.at(-1)?.src).toBe("./voice/leo/welcome.m4a");
  });

  it("the guide then speaks in the chosen voice", async () => {
    voiceSettings.setVoice("mia");
    render(<Guide line="done" />);
    expect(played.at(-1)?.src).toBe("./voice/mia/done.m4a");
  });

  it("a sample plays on request even when the guide is muted, but choosing stays quiet", async () => {
    voiceSettings.setMuted(true);
    render(<Profile />);
    expect(screen.getByRole("checkbox", { name: "The guide speaks aloud" })).not.toBeChecked();
    await userEvent.click(screen.getByRole("radio", { name: "Zac" }));
    expect(played).toHaveLength(0);
    await userEvent.click(screen.getByRole("button", { name: "Play a sample of Jess" }));
    expect(played.map((a) => a.src)).toEqual(["./voice/jess/welcome.m4a"]);
  });

  it("the voice switch and the guide's button share one setting", async () => {
    render(
      <>
        <Profile />
        <Guide line="welcome" />
      </>,
    );
    const toggle = screen.getByRole("checkbox", { name: "The guide speaks aloud" });
    expect(toggle).toBeChecked();
    await userEvent.click(toggle);
    expect(screen.getByRole("button", { name: "Voice off" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Voice off" }));
    expect(toggle).toBeChecked();
    expect(localStorage.getItem("valkyrie.muted")).toBe("0");
  });

  it("ignores an unknown saved voice", () => {
    localStorage.setItem("valkyrie.voice", "../../etc");
    voiceSettings.reload();
    expect(voiceSettings.get().voice).toBe("tara");
  });
});

describe("voice graph", () => {
  it("is still when idle, moves while a clip plays, and stops when it ends", () => {
    const { container } = render(<VoiceGraph />);
    const graph = () => container.querySelector(".voice-graph")!;
    expect(graph()).toHaveAttribute("data-state", "idle");
    expect(graph()).toHaveAttribute("aria-hidden", "true");
    act(() => speak("done", "All done"));
    act(() => played.at(-1)!.onplaying!());
    expect(graph()).toHaveAttribute("data-state", "audio");
    act(() => played.at(-1)!.onended!());
    expect(graph()).toHaveAttribute("data-state", "idle");
  });

  it("is not shown when the guide is muted", () => {
    voiceSettings.setMuted(true);
    const { container } = render(<Guide line="welcome" />);
    expect(container.querySelector(".voice-graph")).toBeNull();
  });
});
