"use client";

import { useEffect, useState } from "react";

type Card = { name?: string; version?: string; capabilities?: { extendedAgentCard?: boolean } };
type Status = "checking" | "online" | "offline";

const CARD_PATH = "/.well-known/agent-card.json";

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      className="copy"
      aria-label={`Copy ${label}`}
      disabled={!text}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        } catch {
          setCopied(false); // clipboard blocked: the text is still selectable
        }
      }}
    >
      {copied ? "Copied" : "Copy"}
    </button>
  );
}

/**
 * Works out this service's own address in the browser and checks the public agent card,
 * so the page is correct wherever Doot runs and holds nothing about its owner.
 */
export default function Connect() {
  const [origin, setOrigin] = useState("");
  const [status, setStatus] = useState<Status>("checking");
  const [card, setCard] = useState<Card | null>(null);

  useEffect(() => {
    setOrigin(window.location.origin);
    const controller = new AbortController();
    fetch(CARD_PATH, { signal: controller.signal, headers: { Accept: "application/json" } })
      .then((r) => {
        if (!r.ok) throw new Error(String(r.status));
        return r.json() as Promise<Card>;
      })
      .then((c) => {
        setCard(c);
        setStatus("online");
      })
      .catch(() => {
        if (!controller.signal.aborted) setStatus("offline");
      });
    return () => controller.abort();
  }, []);

  const base = origin || "https://your-doot-address";
  const cardUrl = `${base}${CARD_PATH}`;
  const example = `curl -sS ${base}/invoke \\
  -H "Authorization: Bearer $DOOT_TOKEN" \\
  -H "A2A-Version: 1.0" \\
  -H "Content-Type: application/json" \\
  -d '{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{
    "messageId":"unique-id","role":"ROLE_USER",
    "parts":[{"text":"How is the project going?"}],
    "metadata":{"skill":"project-status"}}}}'`;

  return (
    <>
      <div className="status" role="status" aria-live="polite">
        <span className={`dot ${status}`} aria-hidden="true" />
        {status === "checking" && "Checking this agent…"}
        {status === "online" && (
          <>
            This agent is <strong>online</strong>
            {card?.name ? ` (${card.name}${card.version ? ` ${card.version}` : ""})` : ""}.
          </>
        )}
        {status === "offline" && "Could not read this agent's card. It may be restarting."}
      </div>

      <dl className="facts">
        <div>
          <dt>Agent card (public)</dt>
          <dd>
            <code>{cardUrl}</code> <CopyButton text={cardUrl} label="agent card address" />
          </dd>
        </div>
        <div>
          <dt>Endpoint (needs a token)</dt>
          <dd>
            <code>{`${base}/invoke`}</code> <CopyButton text={`${base}/invoke`} label="endpoint address" />
          </dd>
        </div>
      </dl>

      <h3>Ask a question</h3>
      <p>
        Send an A2A <code>SendMessage</code> with your token. The topic goes in <code>metadata.skill</code>; the
        question is the text.
      </p>
      <div className="codeblock">
        <pre tabIndex={0}>
          <code>{example}</code>
        </pre>
        <CopyButton text={example} label="example request" />
      </div>
    </>
  );
}
