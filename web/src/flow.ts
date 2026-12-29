import { useCallback, useState } from "react";

export type Step = "folders" | "rules" | "review" | "apply" | "done" | "memory" | "profile" | "help";

/** Pages outside the wizard, opened from the header. */
export const sidePages: Step[] = ["memory", "profile", "help"];
export const wizard: { step: Step; label: string }[] = [
  { step: "folders", label: "Folders" },
  { step: "rules", label: "Rules" },
  { step: "review", label: "Review" },
  { step: "apply", label: "Apply" },
  { step: "done", label: "Done" },
];

/** Where the user is. Kept in sessionStorage so a reload returns to the same place. */
export interface Flow {
  step: Step;
  back?: Step; // the wizard step Memory, Profile or Help returns to
  source?: string;
  dest?: string;
  planId?: string;
  scanJobId?: string;
  applyJobId?: string;
  runId?: string;
  undoJobId?: string;
  note?: string; // shown once on the Review screen after a rescan
}

const KEY = "valkyrie.flow";

function load(): Flow {
  try {
    const f = JSON.parse(sessionStorage.getItem(KEY) ?? "") as Flow;
    if (f && typeof f.step === "string") return f;
  } catch {
    /* fresh start */
  }
  return { step: "folders" };
}

export function useFlow() {
  const [flow, setFlow] = useState<Flow>(load);
  const update = useCallback((patch: Partial<Flow> | ((f: Flow) => Partial<Flow>)) => {
    setFlow((f) => {
      const next = { ...f, ...(typeof patch === "function" ? patch(f) : patch) };
      sessionStorage.setItem(KEY, JSON.stringify(next));
      return next;
    });
  }, []);
  const reset = useCallback(() => {
    const next: Flow = { step: "folders" };
    sessionStorage.setItem(KEY, JSON.stringify(next));
    setFlow(next);
  }, []);
  return { flow, update, reset };
}

export type FlowApi = ReturnType<typeof useFlow>;
