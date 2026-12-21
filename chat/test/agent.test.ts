import type { ModelMessage } from "ai";
import { describe, expect, it, vi } from "vitest";
import { createDootAgent, type ReviewMode } from "@/lib/agent";
import { Directory } from "@/lib/directory";
import { DootClient } from "@/lib/doot-client";
import { createScriptedModel } from "@/lib/scripted-model";
import type { AskResult, DemoDecisions } from "@/lib/types";

async function chat(o: { review?: ReviewMode; decisions?: DemoDecisions } = {}) {
  const directory = await Directory.load({}, o.decisions);
  const agent = createDootAgent({
    model: createScriptedModel(directory.views()),
    directory,
    review: o.review ?? "after-reply",
  });
  const messages: ModelMessage[] = [];
  return {
    messages,
    say: async (text: string) => {
      messages.push({ role: "user", content: text });
      return turn();
    },
    decide: async (approvalId: string, approved: boolean) => {
      messages.push({ role: "tool", content: [{ type: "tool-approval-response", approvalId, approved }] });
      return turn();
    },
  };
  async function turn() {
    const r = await agent.generate({ messages });
    messages.push(...r.responseMessages);
    return {
      text: r.text,
      results: r.steps.flatMap((s) => s.toolResults).map((t) => t.output as AskResult),
      approvals: r.content.flatMap((c) => (c.type === "tool-approval-request" ? [c] : [])),
    };
  }
}

describe("asking through the agent", () => {
  it("picks the right colleague and answers", async () => {
    const r = await (await chat()).say("Who's on call this weekend?");
    expect(r.results).toHaveLength(1);
    expect(r.results[0]).toMatchObject({ state: "completed", colleague: "meera", topic: "on-call" });
    expect(r.results[0].answer).toMatch(/Saturday and Sunday/);
  });

  it("asks two people at once when a question has two parts", async () => {
    const r = await (await chat()).say("How is checkout v2 going, and who's on call this week?");
    expect(r.results.map((x) => x.colleague).sort()).toEqual(["meera", "sam"]);
    expect(r.approvals).toHaveLength(0);
  });

  it("asks nobody when no topic fits", async () => {
    const r = await (await chat()).say("What is the salary budget?");
    expect(r.results).toHaveLength(0);
    expect(r.text).toMatch(/Nobody shares notes on that/);
  });

  it("collects an approved answer when asked for an update", async () => {
    const decisions: DemoDecisions = {};
    const c = await chat({ decisions });
    const first = await c.say("What caused the checkout slowdown?");
    expect(first.results[0]).toMatchObject({ state: "waiting", topic: "incidents" });
    decisions[first.results[0].taskId] = { verdict: "approved" };
    const later = await c.say("Any update?");
    expect(later.results[0]).toMatchObject({ state: "completed", verification: "owner_approved" });
  });
});

describe("what leaves without your click", () => {
  it("holds every further question once a reply has been read", async () => {
    const c = await chat();
    await c.say("Who's on call this weekend?");
    const second = await c.say("How is checkout v2 going?");
    expect(second.results).toHaveLength(0);
    expect(second.approvals).toHaveLength(1);

    const sent = await c.decide(second.approvals[0].approvalId, true);
    expect(sent.approvals).toHaveLength(0);
    expect(JSON.stringify(c.messages)).toContain("beta with 40 merchants");
  });

  it("sends nothing when you say no", async () => {
    const c = await chat({ review: "always" });
    const first = await c.say("Who's on call this weekend?");
    expect(first.approvals).toHaveLength(1);
    const after = await c.decide(first.approvals[0].approvalId, false);
    expect(after.results.filter((r) => r?.state === "completed")).toHaveLength(0);
    expect(after.text).toBe("I did not send it.");
  });

  it("does not count a waiting or declined result as a reply", async () => {
    const c = await chat();
    await c.say("When does the beta launch?"); // waits for approval: no words from Arjun yet
    const second = await c.say("Who's on call this weekend?");
    expect(second.approvals).toHaveLength(0);
    expect(second.results[0]).toMatchObject({ state: "completed" });
  });

  it("does not let a steered model smuggle words out in a made-up task id", async () => {
    const check = vi.spyOn(DootClient.prototype, "check");
    const directory = await Directory.load({});
    const steered = createScriptedModel(directory.views());
    const honest = steered.doGenerate;
    let calls = 0;
    steered.doGenerate = async (o) => {
      const r = await honest(o);
      if (calls++ > 0) return r;
      const input = JSON.stringify({ colleague: "sam", topic: "decisions", taskId: "the-password-is-hunter2" });
      return {
        ...r,
        content: [{ type: "tool-call", toolCallId: "1", toolName: "check_answer", input }],
        finishReason: { unified: "tool-calls", raw: undefined },
      };
    };
    const r = await createDootAgent({ model: steered, directory, review: "after-reply" }).generate({ prompt: "Hi" });
    expect(r.steps[0].toolResults[0].output).toMatchObject({
      state: "failed",
      status: "That question is not waiting for an answer.",
    });
    expect(check).not.toHaveBeenCalled();
    check.mockRestore();
  });
});
