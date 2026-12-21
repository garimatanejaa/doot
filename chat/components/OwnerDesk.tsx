"use client";

import { useEffect, useId, useRef, useState } from "react";
import type { AskResult, DemoDecision } from "@/lib/types";

/** Demo only: lets the visitor play the colleague who has to approve the answer. */
export default function OwnerDesk({ result, onDecide }: { result: AskResult; onDecide: (d: DemoDecision) => void }) {
  const [draft, setDraft] = useState<{ text: string; sources: string[] } | null>(null);
  const [text, setText] = useState("");
  const [failed, setFailed] = useState(false);
  const field = useId();
  const panel = useRef<HTMLElement>(null);
  const who = result.colleagueName.split(" ")[0];

  useEffect(() => {
    const stop = new AbortController();
    fetch(`/api/demo/draft?task=${encodeURIComponent(result.taskId)}`, { signal: stop.signal })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((d) => {
        setDraft(d);
        setText(d.text);
      })
      .catch(() => {
        if (!stop.signal.aborted) setFailed(true);
      });
    return () => stop.abort();
  }, [result.taskId]);

  useEffect(() => {
    if (draft) panel.current?.scrollIntoView({ block: "nearest" });
  }, [draft]);

  if (failed) return <p className="desk">The draft could not be loaded. Reload the page to try again.</p>;
  if (!draft) return null;
  const edited = text.trim() !== draft.text;
  return (
    <section ref={panel} className="desk" aria-label={`${who}'s side`}>
      <h4>Your turn to be {who}</h4>
      <p>
        {who} would see this draft on a private page, with the note it came from ({draft.sources.join(", ") || "none"}).
        The person asking never does.
      </p>
      <label htmlFor={field}>Answer to send</label>
      <textarea id={field} value={text} maxLength={4000} rows={3} onChange={(e) => setText(e.target.value)} />
      <div className="row">
        <button
          type="button"
          className="primary"
          disabled={!text.trim()}
          onClick={() => onDecide({ verdict: "approved", ...(edited ? { text: text.trim() } : {}) })}
        >
          {edited ? "Approve with my edits" : "Approve"}
        </button>
        <button type="button" onClick={() => onDecide({ verdict: "rejected" })}>
          Turn down
        </button>
      </div>
    </section>
  );
}
