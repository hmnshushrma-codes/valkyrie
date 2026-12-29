import { formatBytes, type Job } from "../api/client";

const pct = (done: number, total: number) => (total > 0 ? Math.min(100, Math.floor((done / total) * 100)) : 0);

/** "about 3 min left", rounded the way people say it. */
export function formatTimeLeft(s: number): string {
  if (s < 10) return "a few seconds left";
  if (s < 60) return `about ${Math.ceil(s / 10) * 10} s left`;
  if (s < 3600) return `about ${Math.round(s / 60)} min left`;
  const h = Math.floor(s / 3600);
  const m = Math.round((s % 3600) / 60);
  return m > 0 && h < 10 ? `about ${h} h ${m} min left` : `about ${h} h left`;
}

const base = (p: string) => p.split(/[\\/]/).pop() || p;

export function JobProgress({ job, label }: { job: Job; label: string }) {
  const p = job.progress;
  const overall = p.bytes_total > 0 ? pct(p.bytes_done, p.bytes_total) : pct(p.done, p.total);
  const speed = p.bytes_per_sec ? `${formatBytes(p.bytes_per_sec)}/s` : "";
  const left = p.eta_seconds ? formatTimeLeft(p.eta_seconds) : "";
  const running = job.status === "running";
  const phase = running ? p.phase : undefined;
  const size = p.file_size ?? 0;
  const fileDone = phase === "start" ? 0 : (p.file_bytes ?? 0);
  const filePct = size > 0 ? pct(fileDone, size) : phase === "verifying" ? 100 : 0;
  const verb = phase === "verifying" ? "Checking" : "Copying";
  return (
    <div className="progress-block">
      <div className="progress-label">
        <span>{label}</span>
        <span>
          {p.done.toLocaleString()} of {p.total.toLocaleString()} files · {formatBytes(p.bytes_done)} of {formatBytes(p.bytes_total)}
        </span>
      </div>
      <progress max={100} value={overall} aria-label={label} aria-valuetext={`${overall}%`} />
      {running && (speed || left) && (
        <p className="muted small rate" data-testid="rate">
          {[speed, left].filter(Boolean).join(" · ")}
        </p>
      )}
      {phase && p.current ? (
        <div className={`file-progress phase-${phase}`} data-testid="file-progress">
          <div className="progress-label small">
            <span className="current" title={p.current}>
              {verb} {base(p.current)}
            </span>
            <span>{size > 0 ? `${formatBytes(fileDone)} of ${formatBytes(size)}` : "empty file"}</span>
          </div>
          <progress
            max={100}
            value={filePct}
            aria-label={`${verb} ${base(p.current)}`}
            aria-valuetext={`${filePct}%`}
          />
        </div>
      ) : (
        p.current && (
          <p className="muted small current" title={p.current}>
            {p.current}
          </p>
        )
      )}
    </div>
  );
}
