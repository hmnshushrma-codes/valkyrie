import { useCallback, useEffect, useState } from "react";
import { call, client, type S } from "../api/client";
import { Logo } from "../components/Logo";
import { ErrorView, Loading } from "../components/States";

const reduced = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

/** Startup: the logo fills as each real health check passes. */
export function Splash({ onReady }: { onReady: () => void }) {
  const [health, setHealth] = useState<S["Health"]>();
  const [shown, setShown] = useState(0);
  const [error, setError] = useState<unknown>();

  const run = useCallback(async () => {
    setError(undefined);
    setHealth(undefined);
    setShown(0);
    try {
      setHealth(await call(client.GET("/health")));
    } catch (e) {
      setError(e);
    }
  }, []);
  useEffect(() => {
    void run();
  }, [run]);

  // Reveal checks one by one, unless the user prefers reduced motion.
  useEffect(() => {
    if (!health) return;
    if (reduced()) {
      setShown(health.checks.length);
      return;
    }
    if (shown >= health.checks.length) return;
    const t = setTimeout(() => setShown((n) => n + 1), 220);
    return () => clearTimeout(t);
  }, [health, shown]);

  const checks = health?.checks.slice(0, shown) ?? [];
  const passed = checks.filter((c) => c.ok).length;
  const total = health?.checks.length ?? 5;
  const done = health !== undefined && shown >= health.checks.length;
  const blocking = health?.checks.filter((c) => !c.ok && c.id !== "drives_listed") ?? [];

  return (
    <main className="splash" aria-labelledby="splash-title">
      <Logo fill={passed / total} size={140} title={`Valkyrie: ${passed} of ${total} checks passed`} />
      <h1 id="splash-title">Valkyrie</h1>
      <p className="muted">Copies your files into tidy folders. Your originals are never changed.</p>
      {error ? (
        <ErrorView error={error} onRetry={run} />
      ) : !health ? (
        <Loading label="Running startup checks…" />
      ) : (
        <ul className="checks" aria-label="Startup checks" aria-busy={!done}>
          {(health?.checks ?? []).map((c, i) => (
            <li key={c.id} className={i < shown ? (c.ok ? "ok" : "bad") : "pending"} data-check={c.id}>
              <span className="check-icon" aria-hidden="true">
                {i < shown ? (c.ok ? "✓" : "!") : "·"}
              </span>
              <span>
                {c.label}
                {i < shown && <span className="muted small"> — {c.ok ? c.detail : <strong>{c.detail}</strong>}</span>}
              </span>
              <span className="visually-hidden">{i < shown ? (c.ok ? "passed" : "failed") : "checking"}</span>
            </li>
          ))}
        </ul>
      )}
      {done &&
        (blocking.length === 0 ? (
          <button type="button" className="primary" onClick={onReady} autoFocus>
            Start
          </button>
        ) : (
          <div className="state state-error" role="alert">
            <p>Valkyrie can't start safely until the checks marked ! pass.</p>
            <button type="button" onClick={run}>
              Check again
            </button>
          </div>
        ))}
    </main>
  );
}
