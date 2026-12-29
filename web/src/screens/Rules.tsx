import { useCallback, useEffect, useState } from "react";
import { call, client, type S } from "../api/client";
import { useConnection, useJob } from "../api/events";
import { JobProgress } from "../components/Progress";
import { DisconnectedView, ErrorView, Loading } from "../components/States";
import type { FlowApi } from "../flow";

type Config = S["RulesConfig"];

/** Folder layouts, offered as starting templates. */
const patterns: { value: Config["pattern"]; label: string; hint: string; example: string }[] = [
  { value: "{category}", label: "By type", hint: "Good for Downloads and mixed folders", example: "Documents/invoice.pdf" },
  { value: "{category}/{year}", label: "By type, then year", hint: "Good for documents and paperwork", example: "Documents/2024/invoice.pdf" },
  {
    value: "{category}/{year}/{month}",
    label: "By type, then year and month",
    hint: "A good default for everything",
    example: "Images/2024/07/beach.jpg",
  },
  { value: "{year}/{month}/{category}", label: "By date, then type", hint: "Good for photos and videos from trips", example: "2024/07/Images/beach.jpg" },
];

export function Rules({ flow }: { flow: FlowApi }) {
  const [rules, setRules] = useState<S["RulesResponse"]>();
  const [config, setConfig] = useState<Config>();
  const [error, setError] = useState<unknown>();
  const [saveError, setSaveError] = useState<unknown>();
  const [problems, setProblems] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const conn = useConnection();
  const scanJob = useJob(flow.flow.scanJobId, (j) => {
    if (j.status === "succeeded" && j.plan_id) flow.update({ planId: j.plan_id, step: "review", scanJobId: undefined });
  }, () => flow.update({ scanJobId: undefined }));

  const load = useCallback(async () => {
    setError(undefined);
    try {
      const r = await call(client.GET("/rules"));
      setRules(r);
      setConfig(r.config);
    } catch (e) {
      setError(e);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  // Validate as the user edits.
  useEffect(() => {
    if (!config) return;
    const t = setTimeout(async () => {
      try {
        const v = await call(client.POST("/rules/validate", { body: config }));
        setProblems(v.errors);
      } catch {
        /* shown on save */
      }
    }, 300);
    return () => clearTimeout(t);
  }, [config]);

  const set = <K extends keyof Config>(k: K, v: Config[K]) => setConfig((c) => (c ? { ...c, [k]: v } : c));

  const scan = async () => {
    if (!config || !flow.flow.source || !flow.flow.dest) return;
    setBusy(true);
    setSaveError(undefined);
    try {
      if (JSON.stringify(config) !== JSON.stringify(rules?.config) || rules?.source === "file") {
        const saved = await call(client.PUT("/rules", { body: config }));
        setRules(saved);
      }
      const job = await call(client.POST("/scans", { body: { source: flow.flow.source, dest: flow.flow.dest } }));
      flow.update({ scanJobId: job.id });
    } catch (e) {
      setSaveError(e);
    } finally {
      setBusy(false);
    }
  };

  if (scanJob || flow.flow.scanJobId) {
    return (
      <section className="screen" aria-labelledby="rules-title">
        <h2 id="rules-title">Reading your files</h2>
        <p className="muted">Nothing is copied yet. Valkyrie is reading every file to plan where it goes.</p>
        {scanJob ? <JobProgress job={scanJob} label="Scanning" /> : conn === "offline" ? <DisconnectedView /> : <Loading label="Connecting…" />}
        {scanJob?.status === "failed" && (
          <>
            <ErrorView error={new Error(scanJob.error?.message ?? "The scan failed")} />
            <button type="button" onClick={() => flow.update({ scanJobId: undefined })}>
              Back to rules
            </button>
          </>
        )}
        {scanJob?.status === "running" && (
          <button type="button" className="ghost" onClick={() => client.POST("/jobs/{id}/cancel", { params: { path: { id: scanJob.id } } })}>
            Stop scanning
          </button>
        )}
        {scanJob?.status === "cancelled" && (
          <button type="button" onClick={() => flow.update({ scanJobId: undefined })}>
            Back to rules
          </button>
        )}
      </section>
    );
  }

  if (error) return <ErrorView error={error} onRetry={load} />;
  if (!config || !rules) return <Loading />;

  return (
    <section className="screen" aria-labelledby="rules-title">
      <h2 id="rules-title">How should files be sorted?</h2>
      <p className="muted small">
        {rules.source === "file" ? `Saved in ${rules.path}` : "Built-in rules. Saving creates rules.yaml in Valkyrie's settings folder."}
      </p>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void scan();
        }}
      >
        <fieldset className="templates">
          <legend>Folder layout</legend>
          <p className="muted small">
            Files are sorted into types such as Images, Documents, Videos, Archives and Code. Pick how those folders are arranged.
          </p>
          {patterns.map((p, i) => (
            <label key={p.value} className="template">
              <input
                type="radio"
                name="pattern"
                value={p.value}
                checked={config.pattern === p.value}
                aria-label={p.label}
                aria-describedby={`layout-${i}`}
                onChange={() => set("pattern", p.value)}
              />
              <span>
                <strong aria-hidden="true">{p.label}</strong>
                <span id={`layout-${i}`}>
                  <span className="muted small">{p.hint}.</span> <code className="small">{p.example}</code>
                </span>
              </span>
            </label>
          ))}
        </fieldset>
        <div className="grid2">
          <div className="field">
            <label htmlFor="bundles">App bundles and code folders (.app, .git, node_modules…)</label>
            <select id="bundles" value={config.bundles} onChange={(e) => set("bundles", e.target.value as Config["bundles"])}>
              <option value="skip">Skip them</option>
              <option value="copy_whole">Copy them whole, unsorted</option>
            </select>
          </div>
        </div>
        <details className="advanced">
          <summary>Camera and drone files</summary>
          <p className="muted small">Only matters if the folder has footage from a camera or drone. The defaults suit most devices.</p>
          <div className="grid2">
            <div className="field">
              <label htmlFor="lrf">Low-resolution preview files (.LRF)</label>
              <select id="lrf" value={config.lrf} onChange={(e) => set("lrf", e.target.value as Config["lrf"])}>
                <option value="with_video">Keep next to the video</option>
                <option value="proxies">Put in a Proxies folder</option>
                <option value="leave">Leave them behind</option>
              </select>
            </div>
            <div className="field">
              <label htmlFor="video_time">Video recording times</label>
              <select id="video_time" value={config.video_time} onChange={(e) => set("video_time", e.target.value as Config["video_time"])}>
                <option value="utc">Stored in UTC (most devices)</option>
                <option value="local">Stored in local time</option>
              </select>
            </div>
          </div>
        </details>
        <fieldset>
          <legend>Your rules</legend>
          <p className="muted small">Checked first, in order. Learned rules from Memory come after these.</p>
          {config.rules.length === 0 && <p className="muted">No rules yet. Files are sorted by type.</p>}
          <ol className="rule-list">
            {config.rules.map((r, i) => (
              <li key={i} className="rule-row">
                <label>
                  <span className="visually-hidden">Rule {i + 1} match by</span>
                  <select
                    value={r.glob !== undefined && r.glob !== "" ? "glob" : "ext"}
                    onChange={(e) => {
                      const rs = [...config.rules];
                      rs[i] = e.target.value === "glob" ? { glob: "*", category: r.category } : { ext: [""], category: r.category };
                      set("rules", rs);
                    }}
                  >
                    <option value="ext">Extensions</option>
                    <option value="glob">Name pattern</option>
                  </select>
                </label>
                <label>
                  <span className="visually-hidden">Rule {i + 1} {r.glob !== undefined ? "pattern" : "extensions"}</span>
                  <input
                    type="text"
                    value={r.glob ?? (r.ext ?? []).join(", ")}
                    placeholder={r.glob !== undefined ? "Screen Shot*" : "cr3, arw"}
                    onChange={(e) => {
                      const rs = [...config.rules];
                      rs[i] = r.glob !== undefined ? { ...r, glob: e.target.value } : { ...r, ext: e.target.value.split(",").map((x) => x.trim()) };
                      set("rules", rs);
                    }}
                  />
                </label>
                <span aria-hidden="true">→</span>
                <label>
                  <span className="visually-hidden">Rule {i + 1} category</span>
                  <input type="text" value={r.category} placeholder="Category" onChange={(e) => {
                    const rs = [...config.rules];
                    rs[i] = { ...r, category: e.target.value };
                    set("rules", rs);
                  }} />
                </label>
                <button type="button" className="ghost" aria-label={`Remove rule ${i + 1}`} onClick={() => set("rules", config.rules.filter((_, j) => j !== i))}>
                  Remove
                </button>
              </li>
            ))}
          </ol>
          <button type="button" className="ghost" onClick={() => set("rules", [...config.rules, { ext: [""], category: "" }])}>
            Add a rule
          </button>
        </fieldset>
        {problems.length > 0 && (
          <div className="warn" role="alert">
            <strong>Fix these first:</strong>
            <ul>
              {problems.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </div>
        )}
        {saveError ? <ErrorView error={saveError} /> : null}
        <div className="actions">
          <button type="button" className="ghost" onClick={() => flow.update({ step: "folders" })}>
            Back
          </button>
          <button type="submit" className="primary" disabled={busy || problems.length > 0}>
            Save rules and scan
          </button>
        </div>
      </form>
    </section>
  );
}
