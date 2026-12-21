import type {
  LanguageModelV4,
  LanguageModelV4CallOptions,
  LanguageModelV4Content,
  LanguageModelV4Prompt,
} from "@ai-sdk/provider";
import { MAX_TEXT } from "./messages";
import type { ColleagueView } from "./types";
import { words } from "./words";

// A stand-in for the AI model, so the demo works with no key and costs nothing. It matches
// the words of a question to the topics colleagues share, then drives the same agent loop,
// tools and approvals a real model would. The page says plainly that it is scripted.

const ZERO = {
  inputTokens: { total: 0, noCache: 0, cacheRead: 0, cacheWrite: 0 },
  outputTokens: { total: 0, text: 0, reasoning: 0 },
};

export function createScriptedModel(colleagues: ColleagueView[]): LanguageModelV4 {
  const respond = (o: LanguageModelV4CallOptions) => {
    const content = plan(o.prompt, colleagues);
    const unified = content.some((c) => c.type === "tool-call") ? ("tool-calls" as const) : ("stop" as const);
    return { content, finishReason: { unified, raw: undefined }, usage: ZERO };
  };
  return {
    specificationVersion: "v4",
    provider: "doot",
    modelId: "scripted-demo",
    supportedUrls: {},
    doGenerate: async (o) => ({ ...respond(o), warnings: [] }),
    doStream: async (o) => {
      const { content, finishReason, usage } = respond(o);
      return {
        stream: new ReadableStream({
          start(c) {
            c.enqueue({ type: "stream-start", warnings: [] });
            for (const part of content) {
              if (part.type === "tool-call") c.enqueue(part);
              if (part.type !== "text") continue;
              c.enqueue({ type: "text-start", id: "t" });
              for (const delta of part.text.match(/\S+\s*/g) ?? []) c.enqueue({ type: "text-delta", id: "t", delta });
              c.enqueue({ type: "text-end", id: "t" });
            }
            c.enqueue({ type: "finish", finishReason, usage });
            c.close();
          },
        }),
      };
    },
  };
}

function plan(prompt: LanguageModelV4Prompt, colleagues: ColleagueView[]): LanguageModelV4Content[] {
  const lastUser = prompt.findLastIndex((m) => m.role === "user");
  const outcomes = resultsIn(prompt.slice(lastUser + 1));
  // The page already shows each reply in full, so the script only speaks when there is none.
  if (outcomes.length > 0) return outcomes.includes("denied") ? [say("I did not send it.")] : [];

  const user = prompt[lastUser];
  const question =
    user?.role === "user"
      ? user.content
          .map((p) => (p.type === "text" ? p.text : ""))
          .join(" ")
          .trim()
      : "";

  if (/\b(any (update|news|answer)|check again|approved yet|heard back)\b/i.test(question)) {
    const refs = openRefs(prompt);
    if (refs.length === 0) return [say("Nothing is waiting for approval.")];
    return refs.map((ref) => call("check_answer", { ref }));
  }

  const asks = route(question, colleagues);
  if (asks.length > 0) return asks.map((a) => call("ask_colleague", a));
  const topics = colleagues
    .filter((c) => c.topics.length > 0)
    .map((c) => `${c.name} about ${c.topics.map((t) => t.id.replaceAll("-", " ")).join(" or ")}`);
  return [say(`Nobody shares notes on that. You can ask ${topics.join(", ")}.`)];
}

/** Splits a question into its parts and finds the closest topic for each. */
function route(question: string, colleagues: ColleagueView[]) {
  const asks = new Map<string, { colleague: string; topic: string; question: string }>();
  // Single spaces only, and a few parts at most, so the time this takes stays in step with the length.
  const parts = question
    .slice(0, MAX_TEXT)
    .replace(/\s+/g, " ")
    .split(/\?|,? and (?=(?:who|what|when|why|how|is|are|has|does|did)\b)/i)
    .map((p) => p.trim())
    .filter(Boolean)
    .slice(0, 4);
  for (const part of parts) {
    const asked = new Set(words(part));
    let best = { score: 0, colleague: "", topic: "" };
    for (const c of colleagues) {
      const named = words(c.name).some((w) => asked.has(w)) ? 1 : 0;
      for (const t of c.topics) {
        const hits = new Set(words(`${t.id.replaceAll("-", " ")} ${t.description}`).filter((w) => asked.has(w))).size;
        const score = hits > 0 ? hits + named : 0;
        if (score > best.score) best = { score, colleague: c.id, topic: t.id };
      }
    }
    const key = `${best.colleague}/${best.topic}`;
    if (best.score > 0 && !asks.has(key))
      asks.set(key, {
        colleague: best.colleague,
        topic: best.topic,
        question: `${part[0].toUpperCase()}${part.slice(1)}?`,
      });
  }
  return [...asks.values()];
}

function toolTexts(prompt: LanguageModelV4Prompt): string[] {
  return prompt.flatMap((m) =>
    m.role !== "tool"
      ? []
      : m.content.flatMap((p) => {
          if (p.type !== "tool-result") return [];
          return p.output.type === "text" ? [p.output.value] : p.output.type === "execution-denied" ? ["[denied]"] : [];
        }),
  );
}

/** The state each result starts with; lib/framing.ts writes that first line. */
function resultsIn(prompt: LanguageModelV4Prompt): string[] {
  return toolTexts(prompt).flatMap((text) => /^\[(\w+)\]/.exec(text)?.[1] ?? []);
}

/** The refs of questions still waiting, from the lines lib/framing.ts writes. */
function openRefs(prompt: LanguageModelV4Prompt): string[] {
  const refs = toolTexts(prompt).flatMap((t) =>
    t.startsWith("[waiting] ") ? (/ with ref "([0-9a-f]{12})"\.$/.exec(t)?.[1] ?? []) : [],
  );
  return [...new Set(refs)];
}

function say(text: string): LanguageModelV4Content {
  return { type: "text", text };
}

function call(toolName: string, input: Record<string, string>): LanguageModelV4Content {
  return { type: "tool-call", toolCallId: crypto.randomUUID(), toolName, input: JSON.stringify(input) };
}
