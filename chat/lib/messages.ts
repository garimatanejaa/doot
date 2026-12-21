import { z } from "zod";
import type { DootMessage } from "./agent";
import type { AskResult } from "./types";

// The browser sends the whole conversation with every question, so anyone can send anything.
// Nothing is passed on as it came: each message is rebuilt from the few fields this app uses.
// That leaves out files (which the AI SDK would download), system messages, provider options
// and every kind of part the page does not show.

export const MAX_TEXT = 4000;
const MAX_MESSAGES = 80;
const MAX_PARTS = 40;

/** How much of a conversation is accepted, in characters. A real chat of 15 questions fits. */
export const MAX_CHARS = { demo: 24_000, live: 200_000 };

const topic = z.string().regex(/^[a-z0-9][a-z0-9_-]{0,63}$/);
const colleague = z.string().regex(/^[a-z0-9][a-z0-9-]{0,31}$/);
const line = (max: number) =>
  z
    .string()
    .max(max)
    .regex(/^[^\n\r]*$/);

export const askResult: z.ZodType<AskResult> = z.object({
  state: z.enum(["completed", "waiting", "rejected", "failed"]),
  colleague,
  colleagueName: line(64),
  topic,
  taskId: z.string().regex(/^[A-Za-z0-9_.:-]{0,128}$/),
  answer: z.string().max(65_537),
  label: z.string().max(4001),
  verification: z.enum(["not_verified", "owner_approved", ""]),
  grounded: z.boolean(),
  sources: z
    .array(
      z.object({
        path: z.string().max(501),
        updatedAt: z.string().max(51),
        stale: z.boolean(),
        supersededBy: z.string().max(501).optional(),
      }),
    )
    .max(50),
  status: line(301),
});

export const askInput = z.object({
  colleague: z.string().max(32).describe("The colleague's id from the list"),
  topic: z.string().max(64).describe("One of that colleague's topic ids"),
  question: z.string().min(1).max(2000).describe("One clear question that makes sense on its own"),
});
export const checkInput = z.object({ ref: z.string().max(32).describe("The ref from the waiting result") });

const id = z.string().regex(/^[\w.:-]{1,128}$/);

// Gemini signs its tool calls and refuses a follow-up without the signature. It is the only
// provider field let through.
const signature = z
  .object({
    google: z.object({
      thoughtSignature: z
        .string()
        .max(20_000)
        .regex(/^[A-Za-z0-9+/=_-]+$/),
    }),
  })
  .optional()
  .catch(undefined);

const textPart = z.object({ type: z.literal("text"), text: z.string(), providerMetadata: signature });
const stepStart = z.object({ type: z.literal("step-start") });

const reason = z.string().max(200).optional().catch(undefined);
const answered = (approved: boolean) => z.object({ id, approved: z.literal(approved), reason });

function toolPart<T extends string, I extends z.ZodType>(name: T, input: I) {
  const base = { type: z.literal(name), toolCallId: id, input, callProviderMetadata: signature };
  return z.discriminatedUnion("state", [
    z.object({
      ...base,
      state: z.literal("approval-responded"),
      approval: z.object({ id, approved: z.boolean(), reason }),
    }),
    z.object({
      ...base,
      state: z.literal("output-available"),
      output: askResult,
      approval: answered(true).optional().catch(undefined),
    }),
    z.object({ ...base, state: z.literal("output-denied"), approval: answered(false) }),
    z.object({
      ...base,
      state: z.literal("output-error"),
      errorText: z.string().transform(() => "The question could not be sent."),
      approval: answered(true).optional().catch(undefined),
    }),
    // Tool calls that never ran (stopped, or still waiting for a click) are left out: a
    // question that was not sent has no result for the model to read.
  ]);
}

const assistantPart = z.union([
  textPart,
  stepStart,
  toolPart("tool-ask_colleague", askInput),
  toolPart("tool-check_answer", checkInput),
]);
const envelope = z.object({
  id: z.string().optional(),
  role: z.enum(["user", "assistant"]),
  parts: z.array(z.unknown()),
});

/** Something the person can fix. The message is shown to them. */
export class ChatError extends Error {}

export type Conversation = { messages: DootMessage[]; chars: number; results: AskResult[] };

export function readMessages(raw: unknown[], maxChars: number): Conversation {
  const tooLong = () => new ChatError("This chat has become too long. Start a new one.");
  if (raw.length > MAX_MESSAGES) throw tooLong();

  const messages: DootMessage[] = [];
  raw.forEach((item, n) => {
    const m = envelope.safeParse(item);
    if (!m.success) return;
    if (m.data.parts.length > MAX_PARTS) throw tooLong();
    const parts = m.data.parts.flatMap((p) => {
      if (m.data.role === "assistant") return assistantPart.safeParse(p).data ?? [];
      const text = textPart.safeParse(p).data?.text;
      if (text === undefined) return [];
      if (text.length > MAX_TEXT) throw new ChatError(`A question can be up to ${MAX_TEXT} characters.`);
      return { type: "text" as const, text };
    });
    if (parts.some((p) => p.type !== "step-start")) {
      messages.push({ id: id.safeParse(m.data.id).data ?? `m${n}`, role: m.data.role, parts } as DootMessage);
    }
  });
  if (!messages.some((m) => m.role === "user")) throw new ChatError("Write a question first.");

  const chars = JSON.stringify(messages).length;
  if (chars > maxChars) throw tooLong();
  const results = messages
    .flatMap((m) => m.parts)
    .flatMap((p) => ("output" in p && p.output ? [p.output as AskResult] : []));
  return { messages, chars, results };
}
