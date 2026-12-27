import { useState } from "react";
import { call, client, plural, type Job } from "../api/client";
import { useConnection, useJob } from "../api/events";
import { Dialog } from "../components/Dialog";
import { JobProgress } from "../components/Progress";
import { DisconnectedView, Empty, ErrorView, Loading } from "../components/States";
import type { FlowApi } from "../flow";

export function Done({ flow }: { flow: FlowApi }) {
  const [applyJob, setApplyJob] = useState<Job>();
  const [confirm, setConfirm] = useState(false);
  const [error, setError] = useState<unknown>();
  const [gone, setGone] = useState(false);
  const conn = useConnection();
  const finished = useJob(flow.flow.applyJobId, undefined, () => setGone(true));
  const undo = useJob(flow.flow.undoJobId, undefined, () => setGone(true));
  const job = applyJob ?? finished;
  const r = job?.result;
  const copied = (r?.copied ?? 0) + (r?.already_done ?? 0);

  const startUndo = async () => {
    if (!flow.flow.runId) return;
    setError(undefined);
    try {
      const j = await call(client.POST("/runs/{id}/undo", { params: { path: { id: flow.flow.runId } }, body: { confirm: { files: copied } } }));
      setConfirm(false);
      setApplyJob(job);
      flow.update({ undoJobId: j.id });
    } catch (e) {
      setConfirm(false);
      setError(e);
    }
  };

  if (flow.flow.undoJobId) {
    const u = undo?.result;
    return (
      <section className="screen" aria-labelledby="done-title">
        <h2 id="done-title">{undo?.status === "running" || !undo ? "Undoing" : "Undo finished"}</h2>
        {!undo ? conn === "offline" ? <DisconnectedView /> : <Loading /> : undo.status === "running" ? <JobProgress job={undo} label="Removing copies" /> : null}
        {undo && undo.status !== "running" && (
          <div role="status">
            <p data-testid="undo-result">
              Removed {plural(u?.removed ?? 0, "copy", "copies")}. Your originals were never touched.
            </p>
            {(u?.kept?.length ?? 0) > 0 && (
              <div className="warn">
                <p>Kept {plural(u!.kept!.length, "file")} because they changed after copying:</p>
                <ul>
                  {u!.kept!.map((k) => (
                    <li key={k} className="path">
                      {k}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {undo.error && <ErrorView error={new Error(undo.error.message)} />}
          </div>
        )}
        <div className="actions">
          <button type="button" className="primary" onClick={flow.reset}>
            Sort more files
          </button>
        </div>
      </section>
    );
  }

  if (gone && !job) {
    return (
      <section className="screen" aria-labelledby="done-title">
        <h2 id="done-title">Done</h2>
        <p>Valkyrie was restarted, so the details of this run are in Memory, where you can also undo it.</p>
        <div className="actions">
          <button type="button" onClick={() => flow.update({ step: "memory", back: "folders" })}>
            Open Memory
          </button>
          <button type="button" className="primary" onClick={flow.reset}>
            Sort more files
          </button>
        </div>
      </section>
    );
  }
  if (!job) return conn === "offline" ? <DisconnectedView /> : <Loading />;
  return (
    <section className="screen" aria-labelledby="done-title">
      <h2 id="done-title">Done</h2>
      <dl className="facts" data-testid="done-facts">
        <dt>Copied and checked</dt>
        <dd>{(r?.copied ?? 0).toLocaleString()}</dd>
        {(r?.already_done ?? 0) > 0 && (
          <>
            <dt>Already copied before a restart</dt>
            <dd>{r!.already_done!.toLocaleString()}</dd>
          </>
        )}
        <dt>Skipped</dt>
        <dd>{(r?.skipped ?? 0).toLocaleString()}</dd>
        <dt>Failed</dt>
        <dd>{(r?.failed ?? 0).toLocaleString()}</dd>
      </dl>
      {copied === 0 && (
        <Empty title="No files were copied">
          <p>Everything was skipped or had already been copied, so there is nothing to undo.</p>
        </Empty>
      )}
      {(r?.warnings ?? []).map((w) => (
        <p key={w} className="warn">
          {w}
        </p>
      ))}
      {error ? <ErrorView error={error} /> : null}
      <div className="actions">
        <button type="button" className="ghost" onClick={() => setConfirm(true)} disabled={!flow.flow.runId || copied === 0}>
          Undo this copy
        </button>
        <button type="button" className="primary" onClick={flow.reset}>
          Sort more files
        </button>
      </div>
      <Dialog
        open={confirm}
        title="Undo this copy?"
        onClose={() => setConfirm(false)}
        actions={
          <>
            <button type="button" className="ghost" onClick={() => setConfirm(false)}>
              Cancel
            </button>
            <button type="button" className="primary danger" onClick={startUndo}>
              Remove {plural(copied, "copy", "copies")}
            </button>
          </>
        }
      >
        <p>
          This removes the <strong>{plural(copied, "file")}</strong> this run copied. Files you changed since are kept. Your
          originals are not touched.
        </p>
      </Dialog>
    </section>
  );
}
