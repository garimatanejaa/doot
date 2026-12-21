import { createHash, timingSafeEqual } from "node:crypto";

// Who may use this app. The demo is open. With real colleagues configured, the server holds
// tokens that let it ask in your name, so nothing is served without your password.

export const MIN_PASSWORD = 16;

type Seen = { method: string; host: string | null; origin: string | null; authorization: string | null };

/** Returns a response that stops the request, or null to let it through. */
export function gate(req: Seen, env: Record<string, string | undefined>): Response | null {
  // The browser re-sends a saved password on its own, so another site must not be able to post here.
  if (req.method !== "GET" && req.method !== "HEAD" && req.origin !== null) {
    if (!URL.canParse(req.origin) || new URL(req.origin).host !== req.host)
      return new Response("Refused: this came from another site.", { status: 403 });
  }
  if (!env.DOOT_COLLEAGUES?.trim()) return null;

  const password = env.DOOT_CHAT_PASSWORD ?? "";
  if (password.length < MIN_PASSWORD) {
    return new Response(`This app is not set up yet. DOOT_CHAT_PASSWORD must be at least ${MIN_PASSWORD} characters.`, {
      status: 503,
    });
  }
  const [scheme, value = ""] = (req.authorization ?? "").split(" ");
  const given = scheme.toLowerCase() === "basic" ? Buffer.from(value, "base64").toString("utf8") : "";
  if (same(given.slice(given.indexOf(":") + 1), password) && given.includes(":")) return null;
  return new Response("Sign in to use this app.", {
    status: 401,
    headers: { "WWW-Authenticate": 'Basic realm="Doot chat", charset="UTF-8"' },
  });
}

function same(a: string, b: string): boolean {
  const hash = (s: string) => createHash("sha256").update(s).digest();
  return timingSafeEqual(hash(a), hash(b));
}
