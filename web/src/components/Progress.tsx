import { formatBytes, type Job } from "../api/client";

export function JobProgress({ job, label }: { job: Job; label: string }) {
  const p = job.progress;
  const pct = p.bytes_total > 0 ? Math.floor((p.bytes_done / p.bytes_total) * 100) : p.total > 0 ? Math.floor((p.done / p.total) * 100) : 0;
  return (
    <div className="progress-block">
      <div className="progress-label">
        <span>{label}</span>
        <span>
          {p.done.toLocaleString()} of {p.total.toLocaleString()} files · {formatBytes(p.bytes_done)} of {formatBytes(p.bytes_total)}
        </span>
      </div>
      <progress max={100} value={pct} aria-label={label} aria-valuetext={`${pct}%`} />
      {p.current && (
        <p className="muted small current" title={p.current}>
          {p.current}
        </p>
      )}
    </div>
  );
}
