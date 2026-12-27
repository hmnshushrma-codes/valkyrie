import { useEffect, useState, useSyncExternalStore } from "react";
import { ApiError, call, client, connection, session, type Job } from "./client";

/** The server no longer knows the job, for example after a restart. */
export class JobGone extends Error {
  constructor() {
    super("This job is no longer known to the server.");
  }
}

/**
 * Follows a job over Server-Sent Events. Uses fetch rather than
 * EventSource so the token goes in a header, not the URL. Reconnects with
 * Last-Event-ID if the stream drops while the job is still running.
 */
export function followJob(id: string, onJob: (j: Job) => void, signal: AbortSignal): Promise<Job> {
  let lastId = "";
  let last: Job | undefined;
  const once = async (): Promise<void> => {
    const headers: Record<string, string> = { Authorization: `Bearer ${session.token() ?? ""}` };
    if (lastId) headers["Last-Event-ID"] = lastId;
    const res = await fetch(`/api/v1/jobs/${encodeURIComponent(id)}/events`, { headers, signal });
    if (res.status === 401) {
      session.clear();
      connection.set("signed-out");
      throw new Error("signed out");
    }
    if (res.status === 404) throw new JobGone();
    if (!res.ok || !res.body) throw new Error(`events: ${res.status}`);
    connection.set("online");
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf = "";
    for (;;) {
      const { value, done } = await reader.read();
      if (done) return;
      buf += value;
      let i: number;
      while ((i = buf.indexOf("\n\n")) >= 0) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        let data = "";
        for (const line of block.split("\n")) {
          if (line.startsWith("id: ")) lastId = line.slice(4);
          else if (line.startsWith("data: ")) data += line.slice(6);
        }
        if (data) {
          last = JSON.parse(data) as Job;
          onJob(last);
        }
      }
    }
  };
  return (async () => {
    let delay = 500;
    for (;;) {
      try {
        await once();
        if (last && last.status !== "running") return last;
        // The stream ended early: check the job directly.
        const j = await call(client.GET("/jobs/{id}", { params: { path: { id } } }));
        onJob(j);
        if (j.status !== "running") return j;
      } catch (e) {
        if (signal.aborted || e instanceof JobGone) throw e;
        if (e instanceof ApiError && e.status === 404) throw new JobGone();
        if (connection.get() === "signed-out") throw e;
        connection.set("offline");
      }
      await new Promise((r) => setTimeout(r, delay));
      delay = Math.min(delay * 2, 5000);
    }
  })();
}

/** React hook: the shared connection state. */
export function useConnection() {
  return useSyncExternalStore(connection.subscribe, connection.get);
}

/** React hook: the latest state of a job, or undefined before the first event. */
export function useJob(id: string | undefined, onDone?: (j: Job) => void, onGone?: () => void): Job | undefined {
  const [job, setJob] = useState<Job>();
  useEffect(() => {
    if (!id) return;
    const ac = new AbortController();
    setJob(undefined);
    followJob(id, setJob, ac.signal).then(
      (j) => onDone?.(j),
      (e: unknown) => {
        if (e instanceof JobGone) onGone?.();
      },
    );
    return () => ac.abort();
    // onDone is deliberately not a dependency: it is called once per job.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);
  return job;
}
