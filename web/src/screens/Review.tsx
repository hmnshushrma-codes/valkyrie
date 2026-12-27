import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, call, client, formatBytes, plural, type Plan, type Row, type S } from "../api/client";
import { useJob } from "../api/events";
import { Dialog } from "../components/Dialog";
import { JobProgress } from "../components/Progress";
import { Empty, ErrorView, Loading } from "../components/States";
import type { FlowApi } from "../flow";

const PAGE = 100;
type Filter = "" | "copy" | "skip" | "excluded";
const filters: { value: Filter; label: string }[] = [
  { value: "", label: "All" },
  { value: "copy", label: "Will copy" },
  { value: "skip", label: "Skipped" },
  { value: "excluded", label: "Excluded by you" },
];

function rel(root: string, p: string): string {
  if (p.startsWith(root)) return p.slice(root.length).replace(/^[\\/]/, "");
  return p;
}

/** Turning a correction into a rule: suggest, then confirm. Nothing is saved before confirming. */
function CategoryDialog({ plan, row, onClose, onSaved }: { plan: Plan; row: Row | null; onClose: () => void; onSaved: () => void }) {
  const [category, setCategory] = useState("");
  const [suggestion, setSuggestion] = useState<S["Suggestion"]>();
  const [error, setError] = useState<unknown>();
  useEffect(() => {
    setCategory("");
    setSuggestion(undefined);
    setError(undefined);
  }, [row]);
  if (!row) return null;
  const suggest = async () => {
    setError(undefined);
    try {
      setSuggestion(await call(client.POST("/memory/suggestions", { body: { plan_id: plan.id, row_id: row.id, category: category.trim() } })));
    } catch (e) {
      setError(e);
    }
  };
  const confirm = async () => {
    if (!suggestion) return;
    try {
      await call(client.POST("/memory/rules", { body: { suggestion_id: suggestion.id } }));
      onSaved();
    } catch (e) {
      setError(e);
    }
  };
  const name = row.source.split(/[\\/]/).pop();
  return (
    <Dialog
      open
      title={`Change category of ${name}`}
      onClose={onClose}
      actions={
        <>
          <button type="button" className="ghost" onClick={onClose}>
            Cancel
          </button>
          {suggestion ? (
            <button type="button" className="primary" onClick={confirm}>
              Save this rule
            </button>
          ) : (
            <button type="button" onClick={suggest} disabled={!category.trim()}>
              Suggest a rule
            </button>
          )}
        </>
      }
    >
      <p>
        Currently <strong>{row.category || "not sorted"}</strong>. Valkyrie changes categories through rules, so the
        same kind of file goes to the same place next time too.
      </p>
      {!suggestion ? (
        <div className="field">
          <label htmlFor="new-category">New category</label>
          <input id="new-category" type="text" value={category} onChange={(e) => setCategory(e.target.value)} autoFocus />
        </div>
      ) : (
        <div className="suggestion" role="status">
          <p>
            <strong>Suggested rule:</strong> {suggestion.description}
          </p>
          <p className="muted small">Saving it marks this plan out of date. Rescan to use it. Your exclusions are kept.</p>
        </div>
      )}
      {error ? <ErrorView error={error} /> : null}
    </Dialog>
  );
}

export function Review({ flow }: { flow: FlowApi }) {
  const planId = flow.flow.planId!;
  const [plan, setPlan] = useState<Plan>();
  const [page, setPage] = useState<S["RowsPage"]>();
  const [error, setError] = useState<unknown>();
  const [filter, setFilter] = useState<Filter>("");
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [offset, setOffset] = useState(0);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [editing, setEditing] = useState<Row | null>(null);
  const [rescanJobId, setRescanJobId] = useState<string>();
  const seq = useRef(0);

  const rescanJob = useJob(rescanJobId, (j) => {
    if (j.status === "succeeded" && j.plan_id) {
      const r = j.result;
      const dropped = r?.dropped_exclusions ?? [];
      const note =
        `Rescanned. ${plural(r?.carried_exclusions ?? 0, "exclusion")} kept.` +
          (dropped.length ? ` ${plural(dropped.length, "file")} changed since, so they are included again: ${dropped.map((d) => d.split(/[\\/]/).pop()).join(", ")}.` : "");
      setRescanJobId(undefined);
      flow.update({ planId: j.plan_id, note });
    } else setRescanJobId(undefined);
  });

  const loadPlan = useCallback(async () => {
    try {
      setPlan(await call(client.GET("/plans/{id}", { params: { path: { id: planId } } })));
    } catch (e) {
      setError(e);
    }
  }, [planId]);

  const loadRows = useCallback(async () => {
    const n = ++seq.current;
    try {
      const p = await call(
        client.GET("/plans/{id}/rows", { params: { path: { id: planId }, query: { offset, limit: PAGE, action: filter, q: query } } }),
      );
      if (n === seq.current) {
        setPage(p);
        setError(undefined);
      }
    } catch (e) {
      if (n === seq.current) setError(e);
    }
  }, [planId, offset, filter, query]);

  useEffect(() => {
    void loadPlan();
  }, [loadPlan]);
  useEffect(() => {
    void loadRows();
  }, [loadRows]);
  // Search as you type, without a request per key. Clearing the box
  // applies at once, so the table never shows results for old text.
  useEffect(() => {
    if (search.trim() === query) return;
    const apply = () => {
      setQuery(search.trim());
      setOffset(0);
    };
    if (search.trim() === "") {
      apply();
      return;
    }
    const t = setTimeout(apply, 250);
    return () => clearTimeout(t);
  }, [search, query]);

  const toggle = async (row: Row) => {
    // Show the change at once; the server's answer then corrects counts and
    // the rest of the video's group.
    const lead = row.group ?? row.id;
    const flip = (excluded: boolean) =>
      setPage((p) => p && { ...p, rows: p.rows.map((r) => (r.id === row.id || r.id === lead || r.group === lead) && r.toggleable ? { ...r, excluded } : r) });
    flip(!row.excluded);
    try {
      const body = row.excluded ? { include: [row.id] } : { skip: [row.id] };
      const r = await call(client.PATCH("/plans/{id}/rows", { params: { path: { id: planId } }, body }));
      setPlan(r.plan);
      setWarnings(r.warnings);
      await loadRows();
    } catch (e) {
      flip(row.excluded);
      setError(e);
    }
  };

  const rescan = async () => {
    try {
      const j = await call(client.POST("/plans/{id}/rescan", { params: { path: { id: planId } } }));
      setRescanJobId(j.id);
    } catch (e) {
      setError(e);
    }
  };

  if (rescanJobId) {
    return (
      <section className="screen" aria-labelledby="review-title">
        <h2 id="review-title">Rescanning with your new rule</h2>
        {rescanJob ? <JobProgress job={rescanJob} label="Scanning" /> : <Loading />}
      </section>
    );
  }
  if (error && !plan) return <ErrorView error={error} onRetry={loadPlan} />;
  if (!plan) return <Loading />;

  const applied = plan.run_id !== undefined && plan.run_id !== "";
  const total = page?.total ?? 0;
  return (
    <section className="screen review" aria-labelledby="review-title">
      <h2 id="review-title">Check the plan</h2>
      <p className="summary" data-testid="plan-summary">
        <strong>{plural(plan.counts.copy, "file")}</strong> to copy ({formatBytes(plan.copy_bytes)}) ·{" "}
        {plural(plan.counts.skip, "file")} skipped · {plural(plan.counts.excluded, "file")} excluded by you
      </p>
      {plan.outdated && (
        <div className="warn" role="status">
          <p>
            <strong>This plan is out of date.</strong> A rule changed after it was made. Rescan to use the new rule. Your
            exclusions are kept.
          </p>
          <button type="button" onClick={rescan}>
            Rescan
          </button>
        </div>
      )}
      {flow.flow.note && (
        <p className="note" role="status">
          {flow.flow.note}
        </p>
      )}
      {warnings.map((w) => (
        <p key={w} className="warn" role="alert">
          {w}
        </p>
      ))}
      <div className="toolbar">
        <div role="group" aria-label="Show" className="segmented">
          {filters.map((f) => (
            <button
              key={f.value}
              type="button"
              aria-pressed={filter === f.value}
              onClick={() => {
                setFilter(f.value);
                setQuery(search.trim()); // use what is in the box now
                setOffset(0);
              }}
            >
              {f.label}
            </button>
          ))}
        </div>
        <label className="search">
          <span className="visually-hidden">Search files and reasons</span>
          <input type="search" placeholder="Search files and reasons" value={search} onChange={(e) => setSearch(e.target.value)} />
        </label>
      </div>
      {error ? <ErrorView error={error} onRetry={loadRows} /> : null}
      {!page ? (
        <Loading />
      ) : page.rows.length === 0 ? (
        <Empty title={plan.total_rows === 0 ? "The source folder is empty" : "No files match"}>
          {plan.total_rows === 0 ? <p>There is nothing to copy. Choose another folder.</p> : <p>Try another filter or search.</p>}
        </Empty>
      ) : (
        <div className="table-wrap" tabIndex={0} aria-label="Files in the plan">
          <table className="rows">
            <caption className="visually-hidden">
              Files {offset + 1} to {offset + page.rows.length} of {total}
            </caption>
            <thead>
              <tr>
                <th scope="col">Copy</th>
                <th scope="col">File</th>
                <th scope="col">Goes to</th>
                <th scope="col">Size</th>
                <th scope="col">Why</th>
                <th scope="col">
                  <span className="visually-hidden">Category</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {page.rows.map((r) => {
                const name = rel(plan.source, r.source);
                return (
                  <tr key={r.id} className={r.action === "skip" ? "skipped" : r.excluded ? "excluded" : ""} data-row={r.id}>
                    <td>
                      {r.toggleable ? (
                        <input
                          type="checkbox"
                          checked={!r.excluded}
                          disabled={applied}
                          aria-label={`Copy ${name}${r.group !== null ? " (moves with its video)" : ""}`}
                          onChange={() => toggle(r)}
                        />
                      ) : (
                        <span className="tag">skip</span>
                      )}
                    </td>
                    <td className="path" title={r.source}>
                      {r.group !== null && <span className="tag" title="Moves with its video">sidecar</span>} {name}
                    </td>
                    <td className="path" title={r.destination}>
                      {r.destination ? rel(plan.dest, r.destination) : "—"}
                    </td>
                    <td className="num">{formatBytes(r.size)}</td>
                    <td className="reason">{r.reason}</td>
                    <td>
                      {r.action === "copy" && !applied && (
                        <button type="button" className="ghost small" onClick={() => setEditing(r)} aria-label={`Change category of ${name}`}>
                          Category…
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {page && total > PAGE && (
        <nav className="pager" aria-label="Pages">
          <button type="button" className="ghost" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>
            Previous
          </button>
          <span>
            {(offset + 1).toLocaleString()}–{Math.min(offset + PAGE, total).toLocaleString()} of {total.toLocaleString()}
          </span>
          <button type="button" className="ghost" disabled={offset + PAGE >= total} onClick={() => setOffset(offset + PAGE)}>
            Next
          </button>
        </nav>
      )}
      <div className="actions">
        <button type="button" className="ghost" onClick={() => flow.update({ step: "rules" })}>
          Back
        </button>
        <a className="button ghost" href={`/api/v1/plans/${plan.id}/manifest`} onClick={(e) => downloadManifest(e, plan.id)}>
          Download manifest
        </a>
        <button type="button" className="primary" disabled={plan.counts.copy === 0} onClick={() => flow.update({ step: "apply" })}>
          Next: copy
        </button>
      </div>
      <CategoryDialog
        plan={plan}
        row={editing}
        onClose={() => setEditing(null)}
        onSaved={() => {
          setEditing(null);
          void loadPlan();
        }}
      />
    </section>
  );
}

/** The manifest needs the token, which a plain link can't send. */
async function downloadManifest(e: React.MouseEvent, id: string) {
  e.preventDefault();
  const r = await client.GET("/plans/{id}/manifest", { params: { path: { id } }, parseAs: "blob" });
  if (!r.data) throw new ApiError(r.response.status, "internal", "download failed", {});
  const url = URL.createObjectURL(r.data as Blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `valkyrie-manifest-${id}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}
