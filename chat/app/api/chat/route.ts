import { APICallError, createAgentUIStreamResponse } from "ai";
import { z } from "zod";
import { createDootAgent } from "@/lib/agent";
import { ConfigError, Directory } from "@/lib/directory";
import { decisionsSchema, handleJson, problem } from "@/lib/http";
import { pickModel } from "@/lib/model";
import { createScriptedModel } from "@/lib/scripted-model";

export const maxDuration = 120; // a Doot may take 90 s to draft an answer

const body = z.object({
  messages: z.array(z.unknown()).min(1),
  review: z.enum(["after-reply", "always"]).default("after-reply"),
  demoDecisions: decisionsSchema,
});

export function POST(req: Request) {
  return handleJson("chat", req, body, async ({ messages, review, demoDecisions }) => {
    if (messages.length > 80) return problem(413, "This chat has become too long. Start a new one.");
    const directory = await Directory.load(process.env, demoDecisions);
    const model = pickModel();
    if (!model && directory.mode === "live") throw new ConfigError("Set ANTHROPIC_API_KEY or GEMINI_API_KEY.");

    return createAgentUIStreamResponse({
      agent: createDootAgent({ model: model ?? createScriptedModel(directory.views()), directory, review }),
      uiMessages: messages,
      abortSignal: req.signal,
      sendReasoning: false,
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
