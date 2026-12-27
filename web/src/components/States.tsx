import { useEffect, useRef, type ReactNode } from "react";
import { ApiError, Disconnected, errorText } from "../api/client";

export function Loading({ label = "Loading…" }: { label?: string }) {
  return (
    <div className="state state-loading" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" />
      {label}
    </div>
  );
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="state state-empty">
      <h3>{title}</h3>
      {children}
    </div>
  );
}

export function DisconnectedView({ onRetry }: { onRetry?: () => void }) {
  return (
    <div className="state state-offline" role="alert">
      <h3>Valkyrie is not answering</h3>
      <p>
        The app in your terminal may have stopped. Start it again with <code>valkyrie serve</code>. A copy that was
        running can be resumed from the Memory screen.
      </p>
      {onRetry && (
        <button type="button" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  );
}

export function ErrorView({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (error instanceof Disconnected) return <DisconnectedView onRetry={onRetry} />;
  return <ErrorBox error={error} onRetry={onRetry} />;
}

function ErrorBox({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => ref.current?.focus(), [error]);
  return (
    <div className="state state-error" role="alert" tabIndex={-1} ref={ref}>
      <h3>Something went wrong</h3>
      <p>{errorText(error)}</p>
      {error instanceof ApiError && <p className="muted small">Code: {error.code}</p>}
      {onRetry && (
        <button type="button" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  );
}

/** Shows loading, error or the content, in that order. */
export function Async<T>({
  value,
  error,
  retry,
  children,
}: {
  value: T | undefined;
  error: unknown;
  retry?: () => void;
  children: (v: T) => ReactNode;
}) {
  if (error) return <ErrorView error={error} onRetry={retry} />;
  if (value === undefined) return <Loading />;
  return <>{children(value)}</>;
}
