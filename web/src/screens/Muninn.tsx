import { useCallback, useEffect, useState } from "react";
import { call, client, plural, type Run, type S } from "../api/client";
import { useJob } from "../api/events";
import { Dialog } from "../components/Dialog";
import { JobProgress } from "../components/Progress";
import { Empty, ErrorView, Loading } from "../components/States";
import type { FlowApi } from "../flow";

/** One phrase per run. An undone run says so, rather than "0 copied". */
export function runResult(r: Run): string {
  switch (r.status) {
    case "undone":
      return "Undone";
    case "running":
      return `Copying… ${plural(r.copied, "file")} so far`;
    case "interrupted":
      return `Interrupted after ${plural(r.copied, "file")}`;
    default:
      return `${plural(r.copied, "file")} copied` + (r.failed ? `, ${r.failed.toLocaleString()} failed` : "");
  }
}

export function Muninn({ flow }: { flow: FlowApi }) {
  const [mem, setMem] = useState<S["Memory"]>();
  const [error, setError] = useState<unknown>();
  const [forget, setForget] = useState<S["LearnedRule"] | null>(null);
  const [undoRun, setUndoRun] = useState<Run | null>(null);
  const [jobId, setJobId] = useState<string>();
  const [actionError, setActionError] = useState<unknown>();

  const load = useCallback(async () => {
    setError(undefined);
    try {
      setMem(await call(client.GET("/memory")));
    } catch (e) {
      setError(e);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  const job = useJob(jobId, () => {
    void load();
  });

  const doForget = async () => {
    if (!forget) return;
    try {
      await call(client.DELETE("/memory/rules/{id}", { params: { path: { id: forget.id } } }));
      setForget(null);
      void load();
    } catch (e) {
      setForget(null);
      setActionError(e);
    }
  };
  const resume = async (r: Run) => {
    setActionError(undefined);
    try {
      const j = await call(client.POST("/runs/{id}/resume", { params: { path: { id: r.id } } }));
      setJobId(j.id);
    } catch (e) {
      setActionError(e);
    }
  };
  const doUndo = async () => {
    if (!undoRun) return;
    setActionError(undefined);
    try {
      const j = await call(client.POST("/runs/{id}/undo", { params: { path: { id: undoRun.id } }, body: { confirm: { files: undoRun.copied } } }));
      setUndoRun(null);
      setJobId(j.id);
    } catch (e) {
      setUndoRun(null);
      setActionError(e);
    }
  };

  return (
    <section className="screen" aria-labelledby="memory-title">
      <h2 id="memory-title">Memory</h2>
      <p className="muted">Muninn remembers file types, the rules you confirmed and what was copied. It stays on this computer.</p>
      {actionError ? <ErrorView error={actionError} /> : null}
      {job && job.status === "running" && <JobProgress job={job} label={job.kind === "undo" ? "Undoing" : "Resuming copy"} />}
      {job && job.status !== "running" && (
        <p className="note" role="status">
          {job.kind === "undo" ? `Undo finished: removed ${plural(job.result?.removed ?? 0, "copy", "copies")}.` : `Copy finished: ${plural((job.result?.copied ?? 0) + (job.result?.already_done ?? 0), "file")} copied.`}
          {job.error && ` ${job.error.message}`}
        </p>
      )}
      {error ? (
        <ErrorView error={error} onRetry={load} />
      ) : !mem ? (
        <Loading />
      ) : (
        <>
          <h3>Learned rules</h3>
          {mem.rules.length === 0 ? (
            <Empty title="No learned rules yet">
              <p>Change a file's category on the Review screen and confirm it to teach Valkyrie a rule.</p>
            </Empty>
          ) : (
            <table className="rows compact">
              <thead>
                <tr>
                  <th scope="col">Rule</th>
                  <th scope="col">Category</th>
                  <th scope="col">Saved</th>
                  <th scope="col">
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {mem.rules.map((r) => (
                  <tr key={r.id} data-rule={r.id}>
                    <td>
                      {r.kind === "ext" ? `.${r.pattern} files` : `Named ${r.pattern}`}
                      {r.note && <div className="muted small">{r.note}</div>}
                    </td>
                    <td>{r.category}</td>
                    <td>{new Date(r.confirmed_at).toLocaleString()}</td>
                    <td>
                      <button type="button" className="ghost small" onClick={() => setForget(r)} aria-label={`Forget rule for ${r.pattern}`}>
                        Forget
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <h3>Past runs</h3>
          {mem.runs.length === 0 ? (
            <Empty title="Nothing copied yet" />
          ) : (
            <table className="rows compact">
              <thead>
                <tr>
                  <th scope="col">Started</th>
                  <th scope="col">Into</th>
                  <th scope="col">Result</th>
                  <th scope="col">
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {mem.runs.map((r) => (
                  <tr key={r.id} data-run={r.id}>
                    <td>{new Date(r.started_at).toLocaleString()}</td>
                    <td className="path" title={r.dest}>
                      {r.dest}
                    </td>
                    <td>
                      <span className={`tag status-${r.status}`}>{runResult(r)}</span>
                    </td>
                    <td className="row-actions">
                      {r.resumable && (
                        <button type="button" className="small" onClick={() => resume(r)} disabled={job?.status === "running"}>
                          Resume
                        </button>
                      )}
                      {r.status !== "undone" && r.status !== "running" && r.copied > 0 && (
                        <button type="button" className="ghost small" onClick={() => setUndoRun(r)} disabled={job?.status === "running"}>
                          Undo
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <h3>Known file types</h3>
          {mem.file_types.length === 0 ? (
            <Empty title="No file types yet" />
          ) : (
            <ul className="types" aria-label="Known file types">
              {mem.file_types.map((t) => (
                <li key={t.ext}>
                  <code>.{t.ext}</code> → {t.category} <span className="muted small">({t.origin})</span>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      <div className="actions">
        <button type="button" className="ghost" onClick={() => flow.update((f) => ({ step: f.back ?? "folders" }))}>
          Back
        </button>
      </div>
      <Dialog
        open={forget !== null}
        title="Forget this rule?"
        onClose={() => setForget(null)}
        actions={
          <>
            <button type="button" className="ghost" onClick={() => setForget(null)}>
              Cancel
            </button>
            <button type="button" className="primary danger" onClick={doForget}>
              Forget
            </button>
          </>
        }
      >
        <p>
          Files matching <code>{forget?.pattern}</code> will be sorted by type again. Files already copied stay where they
          are.
        </p>
      </Dialog>
      <Dialog
        open={undoRun !== null}
        title="Undo this run?"
        onClose={() => setUndoRun(null)}
        actions={
          <>
            <button type="button" className="ghost" onClick={() => setUndoRun(null)}>
              Cancel
            </button>
            <button type="button" className="primary danger" onClick={doUndo}>
              Remove {plural(undoRun?.copied ?? 0, "copy", "copies")}
            </button>
          </>
        }
      >
        <p>
          This removes the <strong>{plural(undoRun?.copied ?? 0, "file")}</strong> the run copied, if unchanged. Originals are
          not touched.
        </p>
      </Dialog>
    </section>
  );
}
