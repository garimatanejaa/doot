// A small guard for the public demo: it slows one visitor down and caps the whole instance.
// It lives in memory, so each serverless instance counts alone. Set a spending limit with
// your model provider as well.

const WINDOW_MS = 10 * 60_000;
const PER_INSTANCE = 600;

/** Requests one visitor may make in ten minutes. Checks are cheap (no model) and run on a timer. */
export const PER_VISITOR = { chat: 30, check: 300 };

const seen = new Map<string, number[]>();

/** Records one request and says whether it is allowed. */
export function allow(kind: keyof typeof PER_VISITOR, visitor: string, now = Date.now()): boolean {
  const recent = (key: string) => (seen.get(key) ?? []).filter((t) => t > now - WINDOW_MS);
  if (seen.size > 5000) for (const key of seen.keys()) if (recent(key).length === 0) seen.delete(key);
  const mine = recent(`${kind}:${visitor}`);
  const chats = recent("chats");
  if (mine.length >= PER_VISITOR[kind] || (kind === "chat" && chats.length >= PER_INSTANCE)) return false;
  seen.set(`${kind}:${visitor}`, [...mine, now]);
  if (kind === "chat") seen.set("chats", [...chats, now]);
  return true;
}

export function visitorOf(req: Request): string {
  return req.headers.get("x-forwarded-for")?.split(",")[0].trim() || "local";
}
