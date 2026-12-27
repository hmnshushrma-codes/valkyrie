import raw from "../../../tools/voice/lines.json";

export type LineId = "welcome" | "rules" | "review" | "copying" | "done" | "memory" | "drive_lost";
export type Mood = "happy" | "calm" | "alert";
export interface Line {
  id: LineId;
  mood: Mood;
  text: string;
}

/** Removes performance tags such as <chuckle> that are only for voice generation. */
export function stripTags(text: string): string {
  return text.replace(/<[^>]*>/g, "").replace(/\s{2,}/g, " ").trim();
}

export const lines: Record<LineId, Line> = Object.fromEntries(
  (raw as Line[]).map((l) => [l.id, { ...l, text: stripTags(l.text) }]),
) as Record<LineId, Line>;
