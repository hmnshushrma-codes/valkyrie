import { useCallback, useEffect, useState } from "react";
import { call, client, type S } from "../api/client";
import { Dialog } from "./Dialog";
import { Empty, ErrorView, Loading } from "./States";

/** Browses folders through the server. Only folder names are listed, never files. */
export function FolderPicker({
  open,
  title,
  start,
  onPick,
  onClose,
}: {
  open: boolean;
  title: string;
  start?: string;
  onPick: (path: string) => void;
  onClose: () => void;
}) {
  const [drives, setDrives] = useState<S["Drive"][]>();
  const [listing, setListing] = useState<S["FolderListing"]>();
  const [error, setError] = useState<unknown>();
  const [busy, setBusy] = useState(false);

  const go = useCallback(async (path: string) => {
    setBusy(true);
    setError(undefined);
    try {
      setListing(await call(client.GET("/folders", { params: { query: { path } } })));
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }, []);

  const loadDrives = useCallback(async () => {
    setListing(undefined);
    setError(undefined);
    try {
      setDrives(await call(client.GET("/drives")));
    } catch (e) {
      setError(e);
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    if (start) void go(start);
    else void loadDrives();
  }, [open, start, go, loadDrives]);

  return (
    <Dialog
      open={open}
      title={title}
      onClose={onClose}
      actions={
        <>
          <button type="button" className="ghost" onClick={onClose}>
            Cancel
          </button>
          <button type="button" disabled={!listing} onClick={() => listing && onPick(listing.path)}>
            Use this folder
          </button>
        </>
      }
    >
      <div className="picker">
        <div className="picker-bar">
          <button type="button" className="ghost" onClick={loadDrives}>
            Drives
          </button>
          {listing?.parent && (
            <button type="button" className="ghost" onClick={() => go(listing.parent!)}>
              Up one level
            </button>
          )}
          <span className="picker-path" title={listing?.path}>
            {listing?.path ?? "Choose a drive"}
          </span>
        </div>
        {error ? (
          <ErrorView error={error} onRetry={() => (listing ? go(listing.path) : loadDrives())} />
        ) : busy ? (
          <Loading />
        ) : listing ? (
          listing.entries.length === 0 ? (
            <Empty title="No folders here">
              <p>You can still use this folder.</p>
            </Empty>
          ) : (
            <ul className="picker-list" aria-label="Folders">
              {listing.entries.map((e) => (
                <li key={e.path}>
                  <button type="button" className="row-button" onClick={() => go(e.path)}>
                    <span aria-hidden="true">📁</span> {e.name}
                    {e.symlink && <span className="tag">link, not followed</span>}
                  </button>
                </li>
              ))}
            </ul>
          )
        ) : drives === undefined ? (
          <Loading />
        ) : drives.length === 0 ? (
          <Empty title="No drives found" />
        ) : (
          <ul className="picker-list" aria-label="Drives">
            {drives.map((d) => (
              <li key={d.path}>
                <button type="button" className="row-button" onClick={() => go(d.path)}>
                  <span aria-hidden="true">💽</span> {d.name} <span className="muted small">{d.path}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Dialog>
  );
}
