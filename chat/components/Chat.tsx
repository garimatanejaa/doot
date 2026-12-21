"use client";

import { useChat } from "@ai-sdk/react";
import { DefaultChatTransport, lastAssistantMessageIsCompleteWithApprovalResponses } from "ai";
import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { DootMessage, ReviewMode } from "@/lib/agent";
import { keyOf, outgoing } from "@/lib/clean";
import { load, save } from "@/lib/saved";
import type { AskResult, DemoDecision, DemoDecisions, Setup } from "@/lib/types";
import Colleagues from "./Colleagues";
import OwnerDesk from "./OwnerDesk";
import RichText from "./RichText";
import Slip from "./Slip";

const LOOK_AGAIN_MS = 15_000;

const EXAMPLES = [
  { text: "Who's on call this weekend?", note: "Answered at once" },
  { text: "What caused the checkout slowdown?", note: "Needs Meera's approval" },
  { text: "How is checkout v2 going, and when does the beta launch?", note: "Asks two people" },
];

type Part = DootMessage["parts"][number];

export default function Chat() {
  const [setup, setSetup] = useState<Setup | null>(null);
  const [setupError, setSetupError] = useState("");
  const [input, setInput] = useState("");
  const [review, setReview] = useState<ReviewMode>("after-reply");
  const [decisions, setDecisions] = useState<DemoDecisions>({});
  const [later, setLater] = useState<Record<string, AskResult>>({}); // answers that arrived after the chat turn
  const [restored, setRestored] = useState(false);
  const box = useRef<HTMLTextAreaElement>(null);
  const end = useRef<HTMLDivElement>(null);

  // The transport reads these when it sends, so it always has the latest values.
  const latest = useRef({ review, demoDecisions: decisions });
  latest.current = { review, demoDecisions: decisions };
  const transport = useMemo(
    () => new DefaultChatTransport<DootMessage>({ api: "/api/chat", body: () => latest.current }),
    [],
  );

  const { messages, setMessages, sendMessage, addToolApprovalResponse, status, stop, error, clearError } =
    useChat<DootMessage>({
      transport,
      sendAutomaticallyWhen: lastAssistantMessageIsCompleteWithApprovalResponses,
    });
  const busy = status === "submitted" || status === "streaming";

  useEffect(() => {
    const s = load();
    if (s) {
      setMessages(s.messages);
      setDecisions(s.decisions);
      setLater(s.later);
      setReview(s.review);
    }
    setRestored(true);
    fetch("/api/colleagues")
      .then(async (r) => (r.ok ? setSetup(await r.json()) : setSetupError(await r.text())))
      .catch(() => setSetupError("The app could not be reached. Reload the page to try again."));
  }, [setMessages]);

  useEffect(() => {
    if (restored && !busy) save({ messages, decisions, later, review });
  }, [restored, busy, messages, decisions, later, review]);

  useEffect(() => {
    if (messages.length > 0) end.current?.scrollIntoView({ block: "end" });
  }, [messages]);

  const lookAgain = useCallback(async (r: AskResult, demoDecisions: DemoDecisions) => {
    const res = await fetch("/api/check", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ colleague: r.colleague, topic: r.topic, taskId: r.taskId, demoDecisions }),
    }).catch(() => null);
    if (!res?.ok) return; // still waiting as far as we know; the next look may work
    const next: AskResult = await res.json();
    if (next.state !== "waiting") setLater((all) => ({ ...all, [keyOf(r)]: next }));
  }, []);

  const answers = messages.flatMap((m) => m.parts).filter(isAnswer);
  // Tasks the agent looked at again itself: that later result stands in for the waiting one.
  const answeredBelow = new Set(
    answers.flatMap((p) =>
      p.type === "tool-check_answer" && p.output.state !== "waiting" && !later[keyOf(p.output)]
        ? [keyOf(p.output)]
        : [],
    ),
  );

  // Once the agent is idle, put late answers into the conversation itself. The agent then
  // knows them, and the rule about questions sent after reading a reply covers them too.
  // setMessages renders again even when nothing changed, so call it only when an answer is due.
  const isDue = (p: Part) => isAnswer(p) && p.output.state === "waiting" && later[keyOf(p.output)] !== undefined;
  const due = !busy && answers.some(isDue);
  useEffect(() => {
    if (!due) return;
    setMessages((all) =>
      all.map((m) => ({
        ...m,
        parts: m.parts.map((p) => (isAnswer(p) && isDue(p) ? { ...p, output: later[keyOf(p.output)] } : p)),
      })),
    );
  });

  // With real colleagues, look for approved answers while the page is open.
  const waiting = answers.flatMap((p) =>
    p.type === "tool-ask_colleague" &&
    p.output.state === "waiting" &&
    !later[keyOf(p.output)] &&
    !answeredBelow.has(keyOf(p.output))
      ? [p.output]
      : [],
  );
  const waitingKey = waiting.map(keyOf).join();
  const waitingNow = useRef(waiting);
  waitingNow.current = waiting;
  useEffect(() => {
    if (setup?.mode !== "live" || !waitingKey) return;
    const timer = setInterval(() => {
      if (!document.hidden) for (const w of waitingNow.current) void lookAgain(w, {});
    }, LOOK_AGAIN_MS);
    return () => clearInterval(timer);
  }, [setup?.mode, waitingKey, lookAgain]);

  const decide = (r: AskResult, d: DemoDecision) => {
    const next = { ...decisions, [r.taskId]: d };
    setDecisions(next);
    void lookAgain(r, next);
  };

  const ask = (text: string) => {
    if (!text.trim() || busy || !setup) return;
    clearError();
    void sendMessage({ text: text.trim() });
    setInput("");
  };

  const startOver = () => {
    void stop();
    setMessages([]);
    setDecisions({});
    setLater({});
    clearError();
    box.current?.focus();
  };

  const pick = (text: string) => {
    setInput(text);
    box.current?.focus();
  };

  const nameOf = (id: string | undefined) => setup?.colleagues.find((c) => c.id === id)?.name ?? "your colleague";

  function renderPart(p: Part, key: string, m: DootMessage) {
    if (p.type === "text") {
      if (!p.text) return null;
      // The agent wrote this before a waiting answer arrived, so say so instead of contradicting the slip.
      const arrived = m.parts.flatMap((x) => (isAnswer(x) && later[keyOf(x.output)] ? [x.output.colleagueName] : []));
      return (
        <div key={key} className={arrived.length > 0 ? "says quiet" : "says"}>
          {arrived.length > 0 && <p>Written before {[...new Set(arrived)].join(" and ")} replied:</p>}
          <RichText text={p.text} />
        </div>
      );
    }
    if (p.type !== "tool-ask_colleague" && p.type !== "tool-check_answer") return null;
    const question = p.type === "tool-ask_colleague" ? outgoing(p.input?.question) : undefined;

    switch (p.state) {
      case "approval-requested":
        if (p.type !== "tool-ask_colleague") return null;
        if (m !== messages.at(-1)) return <NotSent key={key} question={question} />; // you moved on without sending it
        return (
          <section key={key} className="outgoing" aria-label="Question waiting for you">
            <h3>
              Send this to {nameOf(p.input.colleague)} about {p.input.topic.replaceAll("-", " ")}?
            </h3>
            <blockquote>{question}</blockquote>
            <p>{p.approval.requestReason}</p>
            <div className="row">
              <button
                type="button"
                className="primary"
                onClick={() => addToolApprovalResponse({ id: p.approval.id, approved: true })}
              >
                Send question
              </button>
              <button type="button" onClick={() => addToolApprovalResponse({ id: p.approval.id, approved: false })}>
                Don&rsquo;t send
              </button>
            </div>
          </section>
        );
      case "output-available": {
        const r = later[keyOf(p.output)] ?? p.output;
        const who = r.colleagueName;
        if (p.type === "tool-check_answer" && later[keyOf(r)]) return null; // shown where it was first asked
        if (r.state === "waiting" && (p.type === "tool-check_answer" || answeredBelow.has(keyOf(r)))) {
          return (
            <p key={key} className="quiet">
              {p.type === "tool-check_answer"
                ? `${who} has not approved it yet.`
                : `Asked ${who}: ${question} The answer is below.`}
            </p>
          );
        }
        return (
          <Fragment key={key}>
            <Slip result={r} question={question}>
              {r.state === "waiting" && setup?.mode === "live" && (
                <div className="row">
                  <button type="button" onClick={() => void lookAgain(r, {})}>
                    Check now
                  </button>
                </div>
              )}
            </Slip>
            {r.state === "waiting" && setup?.mode === "demo" && <OwnerDesk result={r} onDecide={(d) => decide(r, d)} />}
          </Fragment>
        );
      }
      case "output-denied":
        return <NotSent key={key} question={question} />;
      case "output-error":
        return (
          <p key={key} className="quiet">
            The question could not be sent.
          </p>
        );
      default:
        return (
          <p key={key} className="quiet" role="status">
            Asking {nameOf(p.type === "tool-ask_colleague" ? p.input?.colleague : undefined)}…
          </p>
        );
    }
  }

  return (
    <div className="frame">
      <a className="skip" href="#ask">
        Skip to the question box
      </a>
      <aside>
        <div className="brand">
          <p className="wordmark">Doot</p>
          <button type="button" onClick={startOver} disabled={messages.length === 0}>
            New chat
          </button>
        </div>
        {setup && <Colleagues setup={setup} onPick={pick} />}
      </aside>

      <main>
        <div className="thread">
          {setupError && (
            <p className="alert" role="alert">
              {setupError}
            </p>
          )}
          {restored && messages.length === 0 && !setupError && (
            <div className="start">
              <h1>Ask a colleague without interrupting them</h1>
              <p>
                Their agent answers from notes they chose to share, and shows you which note. For sensitive topics,
                nothing reaches you until they approve it.
              </p>
              {setup?.mode === "demo" && (
                <ul>
                  {EXAMPLES.map((e) => (
                    <li key={e.text}>
                      <button type="button" onClick={() => ask(e.text)}>
                        <span>{e.text}</span>
                        <small>{e.note}</small>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          {messages.map((m) =>
            m.role === "user" ? (
              <h2 key={m.id} className="asked">
                {m.parts.map((p) => (p.type === "text" ? p.text : "")).join("")}
              </h2>
            ) : (
              <div key={m.id} className="answer">
                {m.metadata?.scripted && (
                  <p className="quiet">A script picked whom to ask. The demo has used up its AI allowance for now.</p>
                )}
                {m.parts.map((p, i) => renderPart(p, `${m.id}-${i}`, m))}
              </div>
            ),
          )}
          {status === "submitted" && (
            <p className="quiet" role="status">
              Finding the right person…
            </p>
          )}
          {error && (
            <p className="alert" role="alert">
              {error.message || "Something went wrong. Try again."}
            </p>
          )}
          <div ref={end} className="end" />
        </div>

        <form
          id="ask"
          onSubmit={(e) => {
            e.preventDefault();
            ask(input);
          }}
        >
          <label htmlFor="question" className="hidden">
            Your question
          </label>
          <div className="composer">
            <textarea
              id="question"
              ref={box}
              rows={1}
              value={input}
              maxLength={4000}
              placeholder="Ask a question"
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  ask(input);
                }
              }}
            />
            {busy ? (
              <button type="button" onClick={() => void stop()}>
                Stop
              </button>
            ) : (
              <button type="submit" className="primary" disabled={!input.trim() || !setup}>
                Ask
              </button>
            )}
          </div>
          <label className="check">
            <input
              type="checkbox"
              checked={review === "always"}
              onChange={(e) => setReview(e.target.checked ? "always" : "after-reply")}
            />
            Show me every question before it is sent
          </label>
        </form>
      </main>
    </div>
  );
}

function NotSent({ question }: { question?: string }) {
  return <p className="quiet">Not sent: {question}</p>;
}

function isAnswer(p: Part): p is Extract<Part, { state: "output-available"; output: AskResult }> {
  return (p.type === "tool-ask_colleague" || p.type === "tool-check_answer") && p.state === "output-available";
}
