import { useCallback, useEffect, useState } from "react";
import { ApiError, call, client, formatBytes, plural, type Plan } from "../api/client";
import { useConnection, useJob } from "../api/events";
import { Dialog } from "../components/Dialog";
import { JobProgress } from "../components/Progress";
import { DisconnectedView, Empty, ErrorView, Loading } from "../components/States";
import type { FlowApi } from "../flow";
import type { LineId } from "../voice/lines";

export function Apply({ flow, say }: { flow: FlowApi; say: (l: LineId) => void }) {
  const planId = flow.flow.planId!;
  const [plan, setPlan] = useState<Plan>();
  const [error, setError] = useState<unknown>();
  const [confirming, setConfirming] = useState(false);
  const [startError, setStartError] = useState<unknown>();
  const conn = useConnection();
  const job = useJob(flow.flow.applyJobId, (j) => {
    if (j.status === "succeeded") flow.update({ step: "done", runId: j.run_id, applyJobId: j.id });
    if (j.error?.code === "drive_lost") say("drive_lost");
  }, () => flow.update({ applyJobId: undefined }));

  const load = useCallback(async () => {
    setError(undefined);
    try {
      setPlan(await call(client.GET("/plans/{id}", { params: { path: { id: planId } } })));
    } catch (e) {
      setError(e);
    }
  }, [planId]);
  useEffect(() => {
    void load();
  }, [load]);
  useEffect(() => {
    if (job?.status === "running") say("copying");
  }, [job?.status, say]);

  const start = async () => {
    if (!plan) return;
    setStartError(undefined);
    try {
      const j = await call(
        client.POST("/plans/{id}/apply", {
          params: { path: { id: plan.id } },
          body: { confirm: { files: plan.counts.copy, bytes: plan.copy_bytes } },
        }),
      );
      setConfirming(false);
      flow.update({ applyJobId: j.id, runId: undefined });
    } catch (e) {
      setConfirming(false);
      setStartError(e);
      if (e instanceof ApiError && e.code === "stale_confirmation") void load();
    }
  };

  const resume = async () => {
    if (!job?.run_id) return;
    try {
      const j = await call(client.POST("/runs/{id}/resume", { params: { path: { id: job.run_id } } }));
      flow.update({ applyJobId: j.id });
    } catch (e) {
      setStartError(e);
    }
  };

  if (flow.flow.applyJobId) {
    return (
      <section className="screen" aria-labelledby="apply-title">
        <h2 id="apply-title">{job?.status === "running" || !job ? "Copying" : job.status === "cancelled" ? "Copying stopped" : "Copying failed"}</h2>
        {!job ? (
          conn === "offline" ? <DisconnectedView /> : <Loading label="Reconnecting to the copy…" />
        ) : (
          <>
            <JobProgress job={job} label="Copying and checking each file" />
            {job.status === "running" && (
              <button
                type="button"
                className="ghost"
                disabled={conn === "offline"}
                onClick={() => client.POST("/jobs/{id}/cancel", { params: { path: { id: job.id } } })}
              >
                Stop after this file
              </button>
            )}
            {(job.status === "failed" || job.status === "cancelled") && (
              <div className={job.status === "failed" ? "state state-error" : "note"} role="alert">
                <p>{job.status === "cancelled" ? "Stopped. Files already copied are kept and checked." : job.error?.message}</p>
                <p className="muted small">Resuming carries on where it stopped. Nothing is copied twice.</p>
                <button type="button" className="primary" onClick={resume} disabled={!job.run_id}>
                  Resume
                </button>
              </div>
            )}
          </>
        )}
        {startError ? <ErrorView error={startError} /> : null}
      </section>
    );
  }

  if (error) return <ErrorView error={error} onRetry={load} />;
  if (!plan) return <Loading />;
  if (plan.counts.copy === 0) {
    return (
      <section className="screen" aria-labelledby="apply-title">
        <h2 id="apply-title">Nothing to copy</h2>
        <Empty title="No files are planned for copying">
          <p>Every file is skipped or excluded. Go back to Review to include files.</p>
        </Empty>
        <div className="actions">
          <button type="button" onClick={() => flow.update({ step: "review" })}>
            Back to review
          </button>
        </div>
      </section>
    );
  }
  return (
    <section className="screen" aria-labelledby="apply-title">
      <h2 id="apply-title">Ready to copy</h2>
      <dl className="facts">
        <dt>Files to copy</dt>
        <dd data-testid="apply-files">{plan.counts.copy.toLocaleString()}</dd>
        <dt>Total size</dt>
        <dd data-testid="apply-bytes">{formatBytes(plan.copy_bytes)}</dd>
        <dt>From</dt>
        <dd className="path">{plan.source}</dd>
        <dt>Into</dt>
        <dd className="path">{plan.dest}</dd>
      </dl>
      {plan.outdated && (
        <p className="warn" role="status">
          This plan was made before your latest rule change. You can still copy it as it is, or go back and rescan.
        </p>
      )}
      {startError ? <ErrorView error={startError} /> : null}
      <div className="actions">
        <button type="button" className="ghost" onClick={() => flow.update({ step: "review" })}>
          Back
        </button>
        <button type="button" className="primary" disabled={plan.counts.copy === 0} onClick={() => setConfirming(true)}>
          Copy {plural(plan.counts.copy, "file")}
        </button>
      </div>
      <Dialog
        open={confirming}
        title="Copy these files?"
        onClose={() => setConfirming(false)}
        actions={
          <>
            <button type="button" className="ghost" onClick={() => setConfirming(false)}>
              Cancel
            </button>
            <button type="button" className="primary" onClick={start}>
              Yes, copy {plural(plan.counts.copy, "file")}
            </button>
          </>
        }
      >
        <p>
          Valkyrie will copy <strong>{plural(plan.counts.copy, "file")}</strong> ({formatBytes(plan.copy_bytes)}) into{" "}
          <span className="path">{plan.dest}</span>.
        </p>
        <p className="muted">Your originals are not changed. Existing files are never replaced.</p>
        {plan.outdated && <p className="warn">This plan does not use your latest rule.</p>}
      </Dialog>
    </section>
  );
}
