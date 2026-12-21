"use client";

import { useState } from "react";
import type { Setup } from "@/lib/types";

const REPO = "https://github.com/garimatanejaa/doot";

/** Everyone you can ask, and about what. On a phone the list starts folded, to leave room for the chat. */
export default function Colleagues({ setup, onPick }: { setup: Setup; onPick: (text: string) => void }) {
  const [open, setOpen] = useState(() => !window.matchMedia("(max-width: 52rem)").matches);
  return (
    <>
      <details className="people-toggle" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>Who you can ask</summary>
        <ul className="people">
          {setup.colleagues.map((c) => (
            <li key={c.id}>
              <h3>{c.name}</h3>
              {c.role && <p>{c.role}</p>}
              {!c.online && <p className="caution">{c.problem}</p>}
              {c.online && c.topics.length === 0 && <p>Shares no topics with you yet.</p>}
              <ul>
                {c.topics.map((t) => (
                  <li key={t.id}>
                    <button
                      type="button"
                      title={t.description}
                      onClick={() => onPick(`Ask ${c.name.split(" ")[0]} about ${t.id.replaceAll("-", " ")}: `)}
                    >
                      {t.id.replaceAll("-", " ")}
                    </button>
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      </details>
      {setup.mode === "demo" && (
        <p className="about">
          This is a demo with made-up colleagues.
          {setup.model === "scripted" && " A script picks whom to ask, in place of an AI model."}{" "}
          <a href={`${REPO}#ask-your-own-colleagues`}>Set it up with your own</a>
        </p>
      )}
    </>
  );
}
