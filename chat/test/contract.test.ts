import { randomUUID } from "node:crypto";
import { beforeAll, describe, expect, it } from "vitest";
import { DEMO_TOKEN, demoFetch, demoUrl } from "@/lib/demo/doot";
import { DootClient } from "@/lib/doot-client";
import type { AskResult, DemoDecisions } from "@/lib/types";

// One set of checks, two servers. It always runs against the demo's sample colleague. In CI
// it also runs against the real Go server (see the chat-e2e job), which is what shows that
// the demo and the TypeScript client agree with Doot itself.

type Server = {
  name: string;
  url: string;
  token: string;
  fetch?: typeof fetch;
  auto: { topic: string; question: string; says: RegExp };
  ask: { topic: string; question: string };
  hidden: string; // a topic that is not on the card
  decide: (taskId: string, verdict: "approved" | "rejected", text?: string) => Promise<void>;
};

const decisions: DemoDecisions = {};
const servers: Server[] = [
  {
    name: "demo colleague",
    url: demoUrl("sam"),
    token: DEMO_TOKEN,
    fetch: demoFetch(decisions),
    auto: { topic: "project-status", question: "How is checkout v2 going?", says: /beta with 40 merchants/ },
    ask: { topic: "decisions", question: "Why did you pick Postgres for the queue?" },
    hidden: "hiring",
    decide: async (id, verdict, text) => {
      decisions[id] = { verdict, text };
    },
  },
];

const env = process.env;
if (env.DOOT_E2E_URL) {
  servers.push({
    name: "real Doot (Go)",
    url: env.DOOT_E2E_URL,
    token: env.DOOT_E2E_TOKEN ?? "",
    auto: { topic: "project-status", question: "How is the project going?", says: /stand-in model/ },
    ask: { topic: "decisions", question: "Why did we choose Go?" },
    hidden: "payroll",
    decide: decideOnOwnerPage,
  });
}

/** Decides the way an owner does: opens the private page, then submits its form. */
async function decideOnOwnerPage(taskId: string, verdict: "approved" | "rejected", text?: string) {
  const base = env.DOOT_E2E_OWNER_URL!;
  const auth = { Authorization: "Basic " + Buffer.from(`owner:${env.DOOT_E2E_OWNER_TOKEN}`).toString("base64") };
  const page = await (await fetch(`${base}/request/${taskId}`, { headers: auth })).text();
  const csrf = /name="csrf" value="([^"]+)"/.exec(page)?.[1];
  if (!csrf) throw new Error("the owner page shows no form for this request");
  const res = await fetch(`${base}/request/${taskId}/${verdict === "approved" ? "approve" : "reject"}`, {
    method: "POST",
    headers: auth,
    body: new URLSearchParams({ csrf, ...(verdict === "approved" ? { text: text ?? "" } : {}) }),
    redirect: "manual",
  });
  if (res.status !== 303) throw new Error(`the owner page answered ${res.status}`);
}

describe.each(servers)("asking the $name", (s) => {
  let client: DootClient;
  beforeAll(async () => {
    client = await DootClient.connect({ id: "x", name: "X", role: "", url: s.url, token: s.token }, s.fetch);
  });

  it("lists only the topics this caller may ask about", async () => {
    const ids = (await client.topics()).map((t) => t.id);
    expect(ids).toContain(s.auto.topic);
    expect(ids).toContain(s.ask.topic);
    expect(ids).not.toContain(s.hidden);
  });

  it("answers an auto topic at once, labelled, with its sources", async () => {
    const r = await client.ask(s.auto.topic, s.auto.question);
    expect(r).toMatchObject({ state: "completed", verification: "not_verified", grounded: true });
    expect(r.answer).toMatch(s.auto.says);
    expect(r.label).toMatch(/^DOOT ANSWER LABEL\nFrom .+'s agent\.\nSources: .+\.md \(updated \d{4}-\d\d-\d\d\)/);
    expect(r.label).toMatch(/Not verified by/);
    expect(r.sources[0].path).toMatch(/\.md$/);
    expect(Date.parse(r.sources[0].updatedAt)).toBeGreaterThan(0);
  });

  it("waits on an ask topic, then returns what the owner approved", async () => {
    const waiting = await client.ask(s.ask.topic, s.ask.question);
    expect(waiting).toMatchObject({ state: "waiting", answer: "" });
    expect(waiting.taskId).not.toBe("");
    expect(await client.check(s.ask.topic, waiting.taskId)).toMatchObject({ state: "waiting" });

    await s.decide(waiting.taskId, "approved", "Edited by the owner.");
    const done = await client.check(s.ask.topic, waiting.taskId);
    expect(done).toMatchObject({ state: "completed", verification: "owner_approved", answer: "Edited by the owner." });
    expect(done.label).toMatch(/Reviewed and approved by/);
  });

  it("reports a draft the owner turned down as declined, without saying more", async () => {
    const waiting = await client.ask(s.ask.topic, s.ask.question);
    await s.decide(waiting.taskId, "rejected");
    expect(await client.check(s.ask.topic, waiting.taskId)).toMatchObject({ state: "rejected", answer: "" });
  });

  it("refuses hidden and unknown topics in the same words", async () => {
    const pick = ({ state, status, answer }: AskResult) => ({ state, status, answer });
    const hidden = pick(await client.ask(s.hidden, "What does everyone earn?"));
    expect(hidden.state).toBe("rejected");
    expect(pick(await client.ask("no-such-topic", "Hello?"))).toEqual(hidden);
  });

  it("refuses a token it does not know", async () => {
    const stranger = await DootClient.connect(
      { id: "x", name: "X", role: "", url: s.url, token: randomUUID() },
      s.fetch,
    );
    await expect(stranger.ask(s.auto.topic, "Hello?")).rejects.toThrow(/did not accept your token/);
  });
});
