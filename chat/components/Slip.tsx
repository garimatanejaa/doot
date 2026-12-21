import type { ReactNode } from "react";
import type { AskResult, Source } from "@/lib/types";
import RichText from "./RichText";

const day = (iso: string) => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime())
    ? "date unknown"
    : d.toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
};

const first = (name: string) => name.split(" ")[0];
const topicName = (id: string) => id.replaceAll("-", " ");

/** One reply from a colleague, with everything needed to judge it. */
export default function Slip({
  result: r,
  question,
  children,
}: {
  result: AskResult;
  question?: string;
  children?: ReactNode;
}) {
  const who = first(r.colleagueName);
  return (
    <article className="slip" data-state={r.state} data-approved={r.verification === "owner_approved" || undefined}>
      <header>
        <h3>
          {r.colleagueName}, {topicName(r.topic)}
        </h3>
        {question && <p className="sent">Asked: {question}</p>}
      </header>

      {r.state === "completed" && (
        <>
          <div className="reply">
            <RichText text={r.answer} />
          </div>
          <footer>
            <div className="proof">
              {r.sources.length > 0 ? (
                r.sources.map((s) => <SourceLine key={s.path} source={s} />)
              ) : (
                <p className="caution">Not based on any note.</p>
              )}
              {r.verification !== "owner_approved" && <p>{who} has not checked this answer.</p>}
              <details>
                <summary>Full label</summary>
                <pre>{r.label}</pre>
              </details>
            </div>
            {r.verification === "owner_approved" && (
              <p className="stamp">
                <span>Approved by</span> {r.colleagueName}
              </p>
            )}
          </footer>
        </>
      )}

      {r.state === "waiting" && (
        <footer>
          <p className="proof">{who} is asked to approve this answer before you see it.</p>
          <p className="stamp empty">Waiting for {who}</p>
        </footer>
      )}
      {r.state === "rejected" && <p className="reply">{who}&rsquo;s agent will not answer this.</p>}
      {r.state === "failed" && <p className="reply">No answer came back. {r.status}</p>}
      {children}
    </article>
  );
}

function SourceLine({ source: s }: { source: Source }) {
  return (
    <p>
      From <strong>{s.path}</strong>, updated {day(s.updatedAt)}
      {s.stale && (
        <span className="caution">
          . {s.supersededBy ? `Replaced by ${s.supersededBy}.` : "This note is overdue for review."}
        </span>
      )}
    </p>
  );
}
