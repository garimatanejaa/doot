import { z } from "zod";
import { ConfigError } from "./directory";
import { gate } from "./gate";
import { allow, visitorOf } from "./limits";

const MAX_BODY = 400_000;

export const decisionsSchema = z
  .record(
    z.string().max(128),
    z.object({ verdict: z.enum(["approved", "rejected"]), text: z.string().max(4000).optional() }),
  )
  .refine((r) => Object.keys(r).length <= 100, "too many decisions")
  .default({});

/** A problem to show the person, as plain text: useChat puts the body in error.message. */
export const problem = (status: number, text: string) =>
  new Response(text, { status, headers: { "Cache-Control": "no-store" } });

/** Checks the rate and size, parses the body and turns setup mistakes into readable errors. */
export async function handleJson<T>(
  kind: "chat" | "check",
  req: Request,
  schema: z.ZodType<T>,
  run: (body: T) => Promise<Response>,
): Promise<Response> {
  const stopped = access(req);
  if (stopped) return stopped;
  if (!allow(kind, visitorOf(req)))
    return problem(429, "That is a lot of questions. Wait a few minutes, then try again.");
  const raw = await req.text();
  if (raw.length > MAX_BODY) return problem(413, "This chat has become too long. Start a new one.");
  let json: unknown;
  try {
    json = JSON.parse(raw);
  } catch {
    return problem(400, "The request could not be read.");
  }
  const body = schema.safeParse(json);
  if (!body.success) return problem(400, "The request could not be read.");
  return guard(req, () => run(body.data));
}

/** The same check as proxy.ts, so an API route never depends on the proxy alone. */
function access(req: Request): Response | null {
  const h = req.headers;
  return gate(
    { method: req.method, host: h.get("host"), origin: h.get("origin"), authorization: h.get("authorization") },
    process.env,
  );
}

export async function guard(req: Request, run: () => Promise<Response>): Promise<Response> {
  const stopped = access(req);
  if (stopped) return stopped;
  try {
    return await run();
  } catch (err) {
    if (err instanceof ConfigError) return problem(503, `This app is not set up yet. ${err.message}`);
    console.error("request failed:", err instanceof Error ? err.name : "unknown");
    return problem(500, "Something went wrong. Try again.");
  }
}
