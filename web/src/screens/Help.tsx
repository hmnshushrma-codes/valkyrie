import { useCallback, useEffect, useState, type ReactNode } from "react";
import { call, client, type S } from "../api/client";
import { Async } from "../components/States";

const sections: { id: string; title: string }[] = [
  { id: "help-what", title: "What Valkyrie does" },
  { id: "help-steps", title: "The five steps" },
  { id: "help-types", title: "What goes where" },
  { id: "help-dates", title: "How dates are chosen" },
  { id: "help-safety", title: "What Valkyrie promises" },
  { id: "help-undo", title: "Stopping, resuming and undoing" },
  { id: "help-memory", title: "Memory and your own rules" },
  { id: "help-privacy", title: "Privacy" },
  { id: "help-cli", title: "Command line" },
];

function Section({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <section className="help-section" aria-labelledby={id}>
      <h3 id={id} tabIndex={-1}>
        {title}
      </h3>
      {children}
    </section>
  );
}

function FileTypes() {
  const [types, setTypes] = useState<S["FileTypeGroup"][]>();
  const [error, setError] = useState<unknown>();
  const load = useCallback(() => {
    setError(undefined);
    call(client.GET("/file-types")).then(setTypes, setError);
  }, []);
  useEffect(load, [load]);
  return (
    <Async value={types} error={error} retry={load}>
      {(groups) => (
        <dl className="type-list">
          {groups.map((g) => (
            <div key={g.category}>
              <dt>{g.category}</dt>
              <dd className={g.extensions.length > 0 ? "exts" : undefined}>
                {g.extensions.length > 0
                  ? g.extensions.map((e) => `.${e}`).join(" ")
                  : "Anything Valkyrie can't recognise, by name or by content."}
              </dd>
            </div>
          ))}
        </dl>
      )}
    </Async>
  );
}

/** The in-app guide. Works for any kind of files, not just cameras. */
export function Help() {
  const jump = (id: string) => {
    const h = document.getElementById(id);
    h?.scrollIntoView({ behavior: "smooth", block: "start" });
    h?.focus({ preventScroll: true });
  };
  return (
    <article className="help" aria-labelledby="help-title">
      <h2 id="help-title">Help</h2>
      <nav aria-label="On this page" className="help-toc">
        <ul>
          {sections.map((s) => (
            <li key={s.id}>
              <button type="button" className="link" onClick={() => jump(s.id)}>
                {s.title}
              </button>
            </li>
          ))}
        </ul>
      </nav>

      <Section id="help-what" title="What Valkyrie does">
        <p>
          Valkyrie tidies a messy folder by <strong>copying</strong> its files into a sorted folder: a Downloads folder, an old laptop backup, a
          phone or camera card, a shared drive, anything. It shows you the full plan first and copies nothing until you approve it. Your
          originals are never changed, moved or deleted.
        </p>
      </Section>

      <Section id="help-steps" title="The five steps">
        <ol>
          <li>
            <strong>Folders.</strong> Choose where the files are, and an empty or existing folder for the sorted copies. They can't be the same
            folder or inside each other.
          </li>
          <li>
            <strong>Rules.</strong> Pick a folder layout, such as "By type" for a Downloads folder or "By date, then type" for trip photos. Add
            your own rules if you like, for example "files named Invoice* go to Invoices".
          </li>
          <li>
            <strong>Review.</strong> See every file and where it will go. Search and filter, untick anything you want to leave out, or change a
            file's category. Duplicates and files already in the destination are skipped automatically.
          </li>
          <li>
            <strong>Copy.</strong> Confirm, then watch progress. Every file is checked after copying. You can stop at any time.
          </li>
          <li>
            <strong>Done.</strong> See what was copied, or undo the whole run.
          </li>
        </ol>
      </Section>

      <Section id="help-types" title="What goes where">
        <p>
          Valkyrie sorts by file type. Your own rules are checked first. A file with no extension, or one Valkyrie doesn't know, is identified by
          its contents (only its first few bytes are read). Anything still unknown goes to Others.
        </p>
        <FileTypes />
      </Section>

      <Section id="help-dates" title="How dates are chosen">
        <p>Layouts with a year or month use the best date each file has:</p>
        <ul>
          <li>Photos, including raw photos: when the picture was taken (EXIF).</li>
          <li>Videos: when recording started. Some cameras store this in local time; you can change that under "Camera and drone files" on the Rules step.</li>
          <li>PDF, Word, Excel, PowerPoint and OpenDocument files: when the document was created, as stored inside it.</li>
          <li>Everything else: when the file was last modified.</li>
        </ul>
        <p>The Review step shows which date each file used.</p>
      </Section>

      <Section id="help-safety" title="What Valkyrie promises">
        <ul>
          <li>Looking at your files never changes them, and Valkyrie only ever copies.</li>
          <li>
            It never overwrites anything. If a name is taken, the copy is called <code>name (2).ext</code>.
          </li>
          <li>Every copy is checked against the original before it gets its final name.</li>
          <li>It checks there is enough space before starting.</li>
          <li>App bundles, photo libraries and code projects are kept whole or skipped, never split up.</li>
        </ul>
      </Section>

      <Section id="help-undo" title="Stopping, resuming and undoing">
        <p>
          If a copy stops (you pressed Stop, a drive was unplugged, the computer slept), open <strong>Memory</strong> and choose Resume. Files
          already copied are not copied again.
        </p>
        <p>
          <strong>Undo</strong> removes the copies a run made. A copy you have since edited is kept, so undo never loses your work.
        </p>
      </Section>

      <Section id="help-memory" title="Memory and your own rules">
        <p>
          When you change a file's category during Review, Valkyrie can remember it as a rule, for example "all .fff files are Raw photos". You
          confirm each rule first. <strong>Memory</strong> lists past runs and everything Valkyrie has learned, and you can make it forget any rule.
        </p>
        <p>
          <strong>Profile</strong> lets you choose the guide's voice, or turn the voice off.
        </p>
      </Section>

      <Section id="help-privacy" title="Privacy">
        <p>
          Valkyrie runs entirely on this computer. It has no account and sends nothing over the internet. This page is served by Valkyrie itself
          and only this browser tab can use it.
        </p>
      </Section>

      <Section id="help-cli" title="Command line">
        <p>Everything here also works from a terminal:</p>
        <pre className="small">
          {`valkyrie scan  --source FOLDER --dest SORTED --out plan.csv
valkyrie apply --manifest plan.csv --source FOLDER --dest SORTED
valkyrie undo
valkyrie --help`}
        </pre>
      </Section>
    </article>
  );
}
