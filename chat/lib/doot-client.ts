import { randomUUID } from "node:crypto";
import { Role, TaskState, type Task } from "@a2a-js/sdk";
import { ClientFactory, JsonRpcTransportFactory, type Client } from "@a2a-js/sdk/client";
import { clean, outgoing, plainId } from "./clean";
import type { AskResult, Source, Topic } from "./types";

// The asking side of Doot over A2A, in TypeScript. It keeps the same promises as the Go
// client in internal/asker: the token goes only to the colleague's own origin, redirects are
// not followed, and a "completed" reply without a label is a failure, not an answer.

export const MAX_QUESTION = 2000;
const CARD_PATH = "/.well-known/agent-card.json";
const REQUEST_TIMEOUT_MS = 100_000; // Doot gives itself at most 90 s to answer
const CARD_TIMEOUT_MS = 10_000;
const MAX_REPLY_BYTES = 1024 * 1024; // an answer is far smaller
const MAX_TOPICS = 20;
const TOPIC = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/** An error whose message is written by us and safe to show. */
export class DootError extends Error {}

export type Colleague = { id: string; name: string; role: string; url: string; token: string };

type Fetch = typeof fetch;

export function checkBaseUrl(raw: string): URL {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    throw new DootError("The address must look like https://host.");
  }
  if (u.protocol !== "https:" && u.protocol !== "http:")
    throw new DootError("The address must look like https://host.");
  if (u.username || u.password) throw new DootError("The address must not hold a user name or password.");
  if (u.protocol === "http:" && !isLoopback(u.hostname)) {
    throw new DootError("The address must use https. Plain http works only for localhost.");
  }
  u.search = "";
  u.hash = "";
  u.pathname = u.pathname.replace(/\/+$/, "");
  return u;
}

function isLoopback(host: string): boolean {
  return host === "localhost" || host === "[::1]" || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host);
}

/** Reads a response into memory, but gives up as soon as it grows past the limit. */
async function limited(res: Response): Promise<Response> {
  const chunks: Uint8Array[] = [];
  let size = 0;
  const reader = res.body?.getReader();
  while (reader) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > MAX_REPLY_BYTES) {
      await reader.cancel();
      throw new DootError("Their Doot sent back far more than an answer, so it was ignored.");
    }
    chunks.push(value);
  }
  const type = res.headers.get("content-type") ?? "application/json";
  return new Response(Buffer.concat(chunks), { status: res.status, headers: { "content-type": type } });
}

/** Adds the token, and only for the colleague's own origin. */
function guardedFetch(origin: string, token: string, base: Fetch): Fetch {
  return async (input, init) => {
    const target = new URL(input instanceof Request ? input.url : input);
    if (target.origin !== origin) throw new DootError("Refused to send your token to another address.");
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    headers.set("Authorization", `Bearer ${token}`);
    const res = await base(input, { ...init, headers, redirect: "error" });
    if (res.status === 401) throw new DootError("Their Doot did not accept your token. It may have been revoked.");
    if (res.status === 429) throw new DootError("You have reached their hourly question limit. Try again later.");
    return limited(res);
  };
}

export class DootClient {
  private constructor(
    private readonly who: Colleague,
    private readonly a2a: Client,
  ) {}

  /** Reads the public agent card and connects to a JSON-RPC endpoint on the same origin. */
  static async connect(who: Colleague, fetchImpl: Fetch = fetch): Promise<DootClient> {
    const base = checkBaseUrl(who.url);
    if (!/^[\x21-\x7e]+$/.test(who.token))
      throw new DootError("The token is missing or holds characters a token cannot have.");

    const prefix = base.origin + (base.pathname === "/" ? "" : base.pathname);
    const factory = new ClientFactory({
      transports: [new JsonRpcTransportFactory({ fetchImpl: guardedFetch(base.origin, who.token, fetchImpl) })],
    });
    try {
      // The card is public, so it is fetched without the token.
      const res = await fetchImpl(prefix + CARD_PATH, {
        headers: { Accept: "application/json" },
        redirect: "error",
        signal: AbortSignal.timeout(CARD_TIMEOUT_MS),
      });
      if (!res.ok) throw new DootError("Their Doot is not reachable right now.");
      const card = await (await limited(res)).json();
      const own = (card.supportedInterfaces ?? []).filter((i: { url?: string; protocolBinding?: string }) => {
        return i?.protocolBinding === "JSONRPC" && URL.canParse(i.url ?? "") && new URL(i.url!).origin === base.origin;
      });
      if (own.length === 0) throw new DootError("Their agent card points to a different address, so nothing was sent.");
      return new DootClient(who, await factory.createFromAgentCard({ ...card, supportedInterfaces: own }));
    } catch (err) {
      throw asDootError(err);
    }
  }

  /** The topics this token may ask about, from the caller's own extended agent card. */
  async topics(): Promise<Topic[]> {
    try {
      const card = await this.a2a.getAgentCard({ signal: AbortSignal.timeout(CARD_TIMEOUT_MS) });
      return (card.skills ?? [])
        .filter((s) => TOPIC.test(s.id))
        .slice(0, MAX_TOPICS)
        .map((s) => ({ id: s.id, description: clean(s.description, 120).replace(/\s+/g, " ") }));
    } catch (err) {
      throw asDootError(err);
    }
  }

  async ask(topic: string, question: string, signal?: AbortSignal): Promise<AskResult> {
    const q = outgoing(question);
    if (!TOPIC.test(topic)) throw new DootError("That is not a topic name.");
    if (!q) throw new DootError("The question is empty.");
    if (Array.from(q).length > MAX_QUESTION) throw new DootError(`Questions can be up to ${MAX_QUESTION} characters.`);
    return this.send({ topic, text: q, signal });
  }

  /** Looks again at a question that was waiting. The server ignores the text. */
  async check(topic: string, taskId: string, signal?: AbortSignal): Promise<AskResult> {
    if (!plainId(taskId)) throw new DootError("That is not a task id.");
    const r = await this.send({ topic, taskId, text: "any update?", signal });
    if (r.taskId !== taskId) throw new DootError("Their Doot replied about a different question, so it was ignored.");
    return r;
  }

  private async send(m: { topic: string; text: string; taskId?: string; signal?: AbortSignal }): Promise<AskResult> {
    const timeout = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
    try {
      const res = await this.a2a.sendMessage(
        {
          tenant: "",
          configuration: undefined,
          metadata: undefined,
          message: {
            messageId: randomUUID(),
            contextId: "",
            taskId: m.taskId ?? "",
            role: Role.ROLE_USER,
            parts: [{ content: { $case: "text", value: m.text }, metadata: undefined, filename: "", mediaType: "" }],
            metadata: m.taskId ? undefined : { skill: m.topic },
            extensions: [],
            referenceTaskIds: [],
          },
        },
        { signal: m.signal ? AbortSignal.any([m.signal, timeout]) : timeout },
      );
      // Doot always replies with a task. A bare message is not an answer.
      if (!("status" in res)) return this.blank(m.topic, "failed", "The reply had no labelled answer.");
      return this.fromTask(res, m.topic);
    } catch (err) {
      throw asDootError(err);
    }
  }

  private blank(topic: string, state: AskResult["state"], status = "", taskId = ""): AskResult {
    return {
      state,
      status,
      topic,
      taskId,
      colleague: this.who.id,
      colleagueName: this.who.name,
      answer: "",
      label: "",
      verification: "",
      grounded: false,
      sources: [],
    };
  }

  private fromTask(t: Task, topic: string): AskResult {
    const taskId = plainId(t.id);
    const status = clean(t.status?.message?.parts.map(partText).join(" "), 300).replace(/\s+/g, " ");
    switch (t.status?.state) {
      case TaskState.TASK_STATE_COMPLETED:
        break;
      case TaskState.TASK_STATE_SUBMITTED:
      case TaskState.TASK_STATE_WORKING:
      case TaskState.TASK_STATE_INPUT_REQUIRED:
        return this.blank(topic, "waiting", status, taskId);
      case TaskState.TASK_STATE_REJECTED:
        return this.blank(topic, "rejected", status, taskId);
      default: // our own words: a failed reply must not bring any of theirs to the model
        return this.blank(topic, "failed", "Their Doot could not produce an answer. Try again later.", taskId);
    }

    for (const art of t.artifacts) {
      const byRole = (role: string) => art.parts.find((p) => p.metadata?.role === role);
      const label = clean(partText(byRole("label")), 4000);
      const answer = clean(partText(byRole("answer")), 64 * 1024);
      if (!label || !answer.trim()) continue;
      const meta = art.metadata?.label ?? {};
      return {
        ...this.blank(topic, "completed", "", taskId),
        label,
        answer,
        // Approved only if the label and its metadata both say so. This is still their Doot's
        // word: a hostile server can claim anything about its own owner.
        verification:
          meta.verification === "owner_approved" &&
          /^Reviewed and approved by /m.test(label) &&
          !/^Not verified by /m.test(label)
            ? "owner_approved"
            : "not_verified",
        grounded: meta.grounded === true,
        sources: Array.isArray(meta.sources) ? meta.sources.slice(0, 50).flatMap(readSource) : [],
      };
    }
    return this.blank(topic, "failed", "The reply had no labelled answer.", taskId);
  }
}

function readSource(s: unknown): Source[] {
  if (typeof s !== "object" || s === null) return [];
  const m = s as Record<string, unknown>;
  const path = clean(m.path, 500);
  if (!path) return [];
  const supersededBy = clean(m.superseded_by, 500);
  return [
    { path, updatedAt: clean(m.updated_at, 50), stale: m.stale === true, ...(supersededBy ? { supersededBy } : {}) },
  ];
}

function partText(p: Task["artifacts"][number]["parts"][number] | undefined): string {
  return p?.content?.$case === "text" ? p.content.value : "";
}

/** Keeps our own messages and replaces everything else, which could repeat the server's words. */
function asDootError(err: unknown): DootError {
  for (let e: unknown = err, i = 0; e instanceof Error && i < 5; e = e.cause, i++) {
    if (e instanceof DootError) return e;
    if (e.name === "TimeoutError") return new DootError("Their Doot took too long to reply.");
    if (e.name === "AbortError") return new DootError("Stopped before a reply came back.");
  }
  return new DootError("Their Doot could not be reached, or its reply could not be read.");
}
