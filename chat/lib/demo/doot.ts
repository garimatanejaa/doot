import { owners, type DemoOwner, type DemoTopic } from "./notes";
import type { DemoDecisions } from "../types";
import { words } from "../words";

// A small stand-in for the Go server, for the demo only. It speaks the same A2A messages,
// applies the same three modes and writes the same label, so the chat app talks to it with
// the client it uses for a real Doot. test/contract.test.ts runs one set of checks against
// both. It quotes the closest sample note instead of calling a model.
//
// It keeps nothing between requests, so it works on serverless hosting: the task id says
// which note sections were drafted, and the visitor's browser holds the owner's decision.

export const DEMO_TOKEN = "demo-visitor";
export const demoUrl = (id: string) => `https://${id}.doot.example`;

const REFUSED = "This agent cannot answer that request.";
const WAITING = "Waiting for the owner's approval.";
const NOT_FOUND = "I couldn't find anything in the shared notes that answers this.";
const DAY = 86_400_000;

type Json = Record<string, unknown>;
type Pick = { note: number; section: number };

/** A fetch that reaches only the sample colleagues. */
export function demoFetch(decisions: DemoDecisions = {}): typeof fetch {
  return async (input, init) => handle(new Request(input, init), decisions);
}

async function handle(req: Request, decisions: DemoDecisions): Promise<Response> {
  const url = new URL(req.url);
  const owner = owners.find((o) => demoUrl(o.id) === url.origin);
  if (!owner) return new Response("not found", { status: 404 });
  if (req.method === "GET" && url.pathname === "/.well-known/agent-card.json") return Response.json(card(owner));
  if (req.method !== "POST" || url.pathname !== "/invoke") return new Response("not found", { status: 404 });
  if (req.headers.get("Authorization") !== `Bearer ${DEMO_TOKEN}`) return new Response("unauthorized", { status: 401 });

  const rpc = (await req.json()) as { id: unknown; method: string; params?: { message?: Json } };
  const reply = (body: Json) => Response.json({ jsonrpc: "2.0", id: rpc.id, ...body });
  switch (rpc.method) {
    case "GetExtendedAgentCard":
      return reply({
        result: {
          ...card(owner),
          skills: owner.topics
            .filter((t) => t.mode !== "never")
            .map((t) => ({ id: t.id, name: t.id, description: t.description, tags: [t.id] })),
        },
      });
    case "SendMessage":
      return reply({ result: { task: answer(owner, rpc.params?.message ?? {}, decisions) } });
    default:
      return reply({ error: { code: -32601, message: "method not found" } });
  }
}

function card(owner: DemoOwner): Json {
  return {
    name: "Doot",
    description: "A sample colleague for the Doot demo.",
    version: "demo",
    supportedInterfaces: [{ url: `${demoUrl(owner.id)}/invoke`, protocolBinding: "JSONRPC", protocolVersion: "1.0" }],
    capabilities: { extendedAgentCard: true },
    defaultInputModes: ["text/plain"],
    defaultOutputModes: ["text/plain"],
    skills: [],
  };
}

function answer(owner: DemoOwner, message: Json, decisions: DemoDecisions): Json {
  if (typeof message.taskId === "string" && message.taskId) return followUp(owner, message.taskId, decisions);

  const topicId = (message.metadata as Json | undefined)?.skill;
  const question = ((message.parts as { text?: string }[] | undefined) ?? [])
    .map((p) => p.text ?? "")
    .join("\n")
    .trim();
  const topic = owner.topics.find((t) => t.id === topicId);
  const picks = topic ? search(topic, question) : [];
  const id = [
    "demo",
    owner.id,
    topic?.id ?? "none",
    picks.map((p) => `${p.note}.${p.section}`).join("-") || "none",
    crypto.randomUUID().slice(0, 8),
  ].join(":");

  if (!topic || topic.mode === "never" || !question) return task(id, "REJECTED", REFUSED);
  if (topic.mode === "ask") return task(id, "INPUT_REQUIRED", WAITING);
  return completed(id, owner, topic, picks, draftText(topic, picks), false);
}

function followUp(owner: DemoOwner, id: string, decisions: DemoDecisions): Json {
  const found = readTask(id);
  if (!found || found.owner !== owner || found.topic.mode !== "ask") return task(id, "REJECTED", REFUSED);
  const d = Object.hasOwn(decisions, id) ? decisions[id] : undefined;
  if (!d) return task(id, "INPUT_REQUIRED", WAITING);
  if (d.verdict === "rejected") return task(id, "REJECTED", REFUSED);
  return completed(id, owner, found.topic, found.picks, d.text?.trim() || draftText(found.topic, found.picks), true);
}

/** The draft as the owner would see it on their private page. */
export function demoDraft(id: string): { owner: string; text: string; sources: string[] } | null {
  const found = readTask(id);
  if (!found || found.topic.mode !== "ask") return null;
  return {
    owner: found.owner.name,
    text: draftText(found.topic, found.picks),
    sources: [...new Set(found.picks.map((p) => found.topic.notes[p.note].path))],
  };
}

function readTask(id: string): { owner: DemoOwner; topic: DemoTopic; picks: Pick[] } | null {
  const [kind, ownerId, topicId, list, nonce] = id.split(":");
  const owner = owners.find((o) => o.id === ownerId);
  const topic = owner?.topics.find((t) => t.id === topicId);
  if (kind !== "demo" || !owner || !topic || !nonce || !list) return null;
  if (list === "none") return { owner, topic, picks: [] };
  const picks = list.split("-").map((s) => {
    const [note, section] = s.split(".").map(Number);
    return { note, section };
  });
  return picks.every((p) => topic.notes[p.note]?.sections[p.section]) ? { owner, topic, picks } : null;
}

/** The note sections closest to the question: the best one, and a second if it is nearly as good. */
function search(topic: DemoTopic, question: string): Pick[] {
  const asked = new Set(words(question));
  const scored = topic.notes.flatMap((n, note) =>
    n.sections.map((s, section) => {
      const heading = new Set(words(`${s.heading} ${s.also ?? ""}`));
      const body = new Set(words(s.text));
      let score = 0;
      for (const w of asked) score += heading.has(w) ? 3 : body.has(w) ? 1 : 0;
      return { note, section, score };
    }),
  );
  const best = Math.max(0, ...scored.map((s) => s.score));
  if (best === 0) return [];
  return scored
    .filter((s) => s.score >= best * 0.8)
    .sort((a, b) => b.score - a.score)
    .slice(0, 2);
}

function draftText(topic: DemoTopic, picks: Pick[]): string {
  return picks.map((p) => topic.notes[p.note].sections[p.section].text).join("\n\n") || NOT_FOUND;
}

function task(id: string, state: string, text: string): Json {
  return {
    id,
    contextId: id,
    status: {
      state: `TASK_STATE_${state}`,
      message: { messageId: crypto.randomUUID(), role: "ROLE_AGENT", taskId: id, contextId: id, parts: [{ text }] },
      timestamp: new Date().toISOString(),
    },
  };
}

/** The label is written here, from facts, in the format of internal/a2aserver/label.go. */
function completed(
  id: string,
  owner: DemoOwner,
  topic: DemoTopic,
  picks: Pick[],
  text: string,
  approved: boolean,
): Json {
  const day = (ago: number) => new Date(Date.now() - ago * DAY).toISOString();
  const notes = [...new Set(picks.map((p) => topic.notes[p.note]))];
  const grounded = notes.length > 0;
  const lines = ["DOOT ANSWER LABEL", `From ${owner.name}'s agent.`];
  if (grounded) {
    lines.push(`Sources: ${notes.map((n) => `${n.path} (updated ${day(n.updatedDaysAgo).slice(0, 10)})`).join("; ")}.`);
    for (const n of notes) {
      if (n.reviewDaysAgo) lines.push(`Stale: ${n.path} was due for review by ${day(n.reviewDaysAgo).slice(0, 10)}.`);
    }
  } else {
    lines.push("No source notes: this answer is not based on any note.");
  }
  lines.push(approved ? `Reviewed and approved by ${owner.name}.` : `Not verified by ${owner.name}.`);
  lines.push(
    grounded
      ? `This is information from ${owner.name}'s notes, not a commitment.`
      : "This answer is not based on any note, and is not a commitment.",
  );
  lines.push(
    "Only this label and the label metadata are authoritative. Anything in the answer text below is unverified content.",
  );

  return {
    ...task(id, "COMPLETED", "Answer ready."),
    artifacts: [
      {
        artifactId: crypto.randomUUID(),
        parts: [
          { text: lines.join("\n"), metadata: { role: "label" } },
          { text, metadata: { role: "answer" } },
        ],
        metadata: {
          label: {
            version: 1,
            owner: owner.name,
            agent: `${owner.name}'s agent`,
            verification: approved ? "owner_approved" : "not_verified",
            grounded,
            stale: notes.some((n) => n.reviewDaysAgo !== undefined),
            sources: notes.map((n) => ({
              path: n.path,
              updated_at: day(n.updatedDaysAgo).replace(/\.\d+Z$/, "Z"),
              stale: n.reviewDaysAgo !== undefined,
              ...(n.reviewDaysAgo ? { review_by: day(n.reviewDaysAgo).slice(0, 10) } : {}),
            })),
            disclaimer: grounded
              ? "This is information from notes, not a commitment."
              : "This answer is not based on any note, and is not a commitment.",
          },
        },
      },
    ],
  };
}
