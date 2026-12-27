import { useState } from "react";
import { FolderPicker } from "../components/FolderPicker";
import type { FlowApi } from "../flow";

function FolderField({
  id,
  label,
  hint,
  value,
  onChange,
}: {
  id: string;
  label: string;
  hint: string;
  value: string;
  onChange: (v: string) => void;
}) {
  const [picking, setPicking] = useState(false);
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <p className="muted small" id={`${id}-hint`}>
        {hint}
      </p>
      <div className="field-row">
        <input
          id={id}
          type="text"
          value={value}
          spellCheck={false}
          autoComplete="off"
          aria-describedby={`${id}-hint`}
          onChange={(e) => onChange(e.target.value)}
          placeholder="Choose a folder"
        />
        <button type="button" onClick={() => setPicking(true)}>
          Browse…
        </button>
      </div>
      <FolderPicker
        open={picking}
        title={label}
        start={value || undefined}
        onClose={() => setPicking(false)}
        onPick={(p) => {
          onChange(p);
          setPicking(false);
        }}
      />
    </div>
  );
}

export function Folders({ flow }: { flow: FlowApi }) {
  const [source, setSource] = useState(flow.flow.source ?? "");
  const [dest, setDest] = useState(flow.flow.dest ?? "");
  const same = source !== "" && source === dest;
  const ready = source.trim() !== "" && dest.trim() !== "" && !same;
  return (
    <section aria-labelledby="folders-title" className="screen">
      <h2 id="folders-title">Choose your folders</h2>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (ready) flow.update({ source: source.trim(), dest: dest.trim(), step: "rules", planId: undefined, scanJobId: undefined, note: undefined });
        }}
      >
        <FolderField
          id="source"
          label="Copy from"
          hint="Valkyrie only reads this folder. Nothing in it is changed, moved or deleted."
          value={source}
          onChange={setSource}
        />
        <FolderField
          id="dest"
          label="Sort into"
          hint="Sorted copies go here. Existing files are never replaced."
          value={dest}
          onChange={setDest}
        />
        {!ready && !same && (
          <p className="muted small" data-testid="folders-empty">
            Choose both folders to continue.
          </p>
        )}
        {same && (
          <p className="warn" role="alert">
            The two folders must be different, and one can't be inside the other.
          </p>
        )}
        <div className="actions">
          <button type="submit" className="primary" disabled={!ready}>
            Next: rules
          </button>
        </div>
      </form>
    </section>
  );
}
