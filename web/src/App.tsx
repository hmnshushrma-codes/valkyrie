import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { call, client, connection, errorText, startSession } from "./api/client";
import { Guide } from "./components/Guide";
import { Logo } from "./components/Logo";
import { DisconnectedView, Loading } from "./components/States";
import { sidePages, useFlow, wizard, type Step } from "./flow";
import { Apply } from "./screens/Apply";
import { Done } from "./screens/Done";
import { Folders } from "./screens/Folders";
import { Help } from "./screens/Help";
import { Muninn } from "./screens/Muninn";
import { Profile } from "./screens/Profile";
import { Review } from "./screens/Review";
import { Rules } from "./screens/Rules";
import { Splash } from "./screens/Splash";
import type { LineId } from "./voice/lines";

const STARTED = "valkyrie.started";
const lineFor: Record<Step, LineId> = {
  folders: "welcome",
  rules: "rules",
  review: "review",
  apply: "review",
  done: "done",
  memory: "memory",
  profile: "welcome",
  help: "welcome",
};

function SignedOut({ reason }: { reason?: string }) {
  return (
    <main className="splash" aria-labelledby="signed-out-title">
      <Logo size={96} fill={0} title="Valkyrie" />
      <h1 id="signed-out-title">Open Valkyrie from its link</h1>
      {reason && <p className="warn">{reason}</p>}
      <p>
        This tab isn't connected. Go to the terminal where <code>valkyrie serve</code> is running and press{" "}
        <kbd>Enter</kbd>. It prints a new link that works once.
      </p>
    </main>
  );
}

export function App() {
  const conn = useSyncExternalStore(connection.subscribe, connection.get);
  const flow = useFlow();
  const [ready, setReady] = useState(false);
  const [started, setStarted] = useState(() => sessionStorage.getItem(STARTED) === "1");
  const [sessionError, setSessionError] = useState<string>();
  const [line, setLine] = useState<LineId | null>(null);

  // Session, then reattach to a job that is still running (after a reload).
  const boot = useCallback(async () => {
    try {
      if (!(await startSession())) return;
      const cur = await call(client.GET("/jobs/current"));
      if (cur) {
        sessionStorage.setItem(STARTED, "1");
        setStarted(true);
        if (cur.kind === "apply") flow.update({ step: "apply", applyJobId: cur.id, planId: cur.plan_id });
        else if (cur.kind === "scan") flow.update({ step: "rules", scanJobId: cur.id });
        else flow.update({ step: "done", undoJobId: cur.id, runId: cur.run_id });
      }
      setReady(true);
    } catch (e) {
      setSessionError(errorText(e));
    }
  }, [flow]);
  useEffect(() => {
    void boot();
    // A link opened in a tab that is already on this page only changes the hash.
    const onHash = () => {
      if (location.hash.includes("code=")) {
        setSessionError(undefined);
        void boot().then(() => connection.get() === "signed-out" || connection.set("online"));
      }
    };
    addEventListener("hashchange", onHash);
    return () => removeEventListener("hashchange", onHash);
    // Runs once on load.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // While disconnected, keep checking whether the server is back.
  useEffect(() => {
    if (conn !== "offline") return;
    const t = setInterval(() => {
      void call(client.GET("/health")).catch(() => undefined);
    }, 3000);
    return () => clearInterval(t);
  }, [conn]);

  useEffect(() => setLine(null), [flow.flow.step]);

  if (conn === "signed-out") return <SignedOut reason={sessionError} />;
  if (!ready) {
    if (conn === "offline") return <DisconnectedView onRetry={boot} />;
    return <Loading label="Connecting to Valkyrie…" />;
  }
  if (!started) {
    return (
      <>
        <Splash
          onReady={() => {
            sessionStorage.setItem(STARTED, "1");
            setStarted(true);
          }}
        />
        <Guide line="welcome" />
      </>
    );
  }

  const step = flow.flow.step;
  const index = wizard.findIndex((w) => w.step === step);
  const reachable = (s: Step): boolean => {
    const f = flow.flow;
    if (f.applyJobId || f.undoJobId || f.scanJobId) return s === step;
    switch (s) {
      case "folders":
        return true;
      case "rules":
        return !!(f.source && f.dest);
      case "review":
      case "apply":
        return !!f.planId;
      default:
        return s === step;
    }
  };
  return (
    <div className="app">
      <a className="skip-link" href="#main">
        Skip to content
      </a>
      <header className="topbar">
        <div className="brand">
          <Logo size={32} title="" />
          <h1 className="brand-name">Valkyrie</h1>
        </div>
        <nav aria-label="Steps">
          <ol className="steps">
            {wizard.map((w, i) => (
              <li key={w.step}>
                <button
                  type="button"
                  className={`step ${i < index ? "past" : ""}`}
                  aria-current={w.step === step ? "step" : undefined}
                  disabled={!reachable(w.step) || w.step === step}
                  onClick={() => flow.update({ step: w.step })}
                >
                  <span className="step-n" aria-hidden="true">
                    {i + 1}
                  </span>
                  {w.label}
                </button>
              </li>
            ))}
          </ol>
        </nav>
        {(["memory", "profile", "help"] as const).map((page) => (
          <button
            key={page}
            type="button"
            className={`ghost ${step === page ? "active" : ""}`}
            aria-current={step === page ? "page" : undefined}
            onClick={() =>
              flow.update((f) =>
                f.step === page
                  ? { step: f.back ?? "folders" }
                  : { step: page, back: sidePages.includes(f.step) ? f.back : f.step },
              )
            }
          >
            {{ memory: "Memory", profile: "Profile", help: "Help" }[page]}
          </button>
        ))}
      </header>
      {conn === "offline" && (
        <div className="banner" role="alert">
          Valkyrie is not answering. Retrying… A copy that was running can be resumed from Memory once it's back.
        </div>
      )}
      <div className="layout">
        <main id="main" tabIndex={-1}>
          {step === "folders" && <Folders flow={flow} />}
          {step === "rules" && <Rules flow={flow} />}
          {step === "review" && flow.flow.planId && <Review key={flow.flow.planId} flow={flow} />}
          {step === "apply" && flow.flow.planId && <Apply flow={flow} say={setLine} />}
          {step === "done" && <Done flow={flow} />}
          {step === "memory" && <Muninn flow={flow} />}
          {step === "profile" && <Profile />}
          {step === "help" && <Help />}
          {(step === "review" || step === "apply") && !flow.flow.planId && (
            <p>
              No plan yet.{" "}
              <button type="button" onClick={() => flow.update({ step: "folders" })}>
                Start again
              </button>
            </p>
          )}
        </main>
        <Guide line={line ?? lineFor[step]} />
      </div>
    </div>
  );
}
