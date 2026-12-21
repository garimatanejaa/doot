import { APICallError, createAgentUIStreamResponse } from "ai";
import { z } from "zod";
import { createDootAgent } from "@/lib/agent";
import { ConfigError, Directory } from "@/lib/directory";
import { decisionsSchema, handleJson, problem } from "@/lib/http";
import { budgets, visitorOf } from "@/lib/limits";
import { MAX_CHARS, readMessages } from "@/lib/messages";
import { pickModel } from "@/lib/model";
import { createScriptedModel } from "@/lib/scripted-model";

export const maxDuration = 120; // a Doot may take 90 s to draft an answer

const body = z.object({
  messages: z.array(z.unknown()).min(1),
  review: z.enum(["after-reply", "always"]).default("after-reply"),
  demoDecisions: decisionsSchema,
});

export function POST(req: Request) {
  return handleJson("chat", req, body, async ({ messages: raw, review, demoDecisions }) => {
    const directory = await Directory.load(process.env, demoDecisions);
    const demo = directory.mode === "demo";
    const { messages, chars, results } = readMessages(raw, MAX_CHARS[directory.mode]);

    let model = pickModel();
    if (!model && !demo) throw new ConfigError("Set ANTHROPIC_API_KEY or GEMINI_API_KEY.");
    let usedUp = false;
    if (model && demo) {
      if (!budgets.visitorChars.take(visitorOf(req.headers), chars))
        return problem(429, "That is a lot of questions. Wait a few minutes, then try again.");
      // Everyone shares one allowance for the paid model. When it runs out the demo keeps working, on its script.
      if (!budgets.allChars.take("all", chars)) {
        model = null;
        usedUp = true;
      }
    }

    return createAgentUIStreamResponse({
      agent: createDootAgent({
        model: model ?? createScriptedModel(directory.views()),
        directory,
        review,
        results,
        maxSteps: demo ? 3 : 6,
      }),
      uiMessages: messages,
      abortSignal: req.signal,
      sendReasoning: false,
      messageMetadata: ({ part }) => (usedUp && part.type === "start" ? { scripted: true } : undefined),
      onError: (err) => {
        // The provider's text can repeat a key or the question, so only the status is logged.
        const status = APICallError.isInstance(err) ? err.statusCode : undefined;
        console.error("chat failed:", err instanceof Error ? err.name : "unknown", status ?? "");
        return status === 429
          ? "The AI model is busy. Try again in a minute."
          : "The AI model could not finish this. Try again.";
      },
    });
  });
}
