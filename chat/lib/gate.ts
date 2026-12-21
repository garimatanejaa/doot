import { createHash, timingSafeEqual } from "node:crypto";
import { budgets, visitorOf } from "./limits";

// Who may use this app. The demo is open. With real colleagues configured, the server holds
// tokens that let it ask in your name, so nothing is served without your password.

export const MIN_PASSWORD = 16;

/** Returns a response that stops the request, or null to let it through. */
export function gate(
  req: Pick<Request, "method" | "headers">,
  env: Record<string, string | undefined>,
): Response | null {
  const h = req.headers;
  // The browser re-sends a saved password on its own, so another site must not be able to post here.
  if (req.method !== "GET" && req.method !== "HEAD") {
    const origin = h.get("origin");
    const site = h.get("sec-fetch-site");
    const elsewhere = origin !== null && (!URL.canParse(origin) || new URL(origin).host !== h.get("host"));
    if (elsewhere || (site !== null && site !== "same-origin" && site !== "none")) {
      return new Response("Refused: this came from another site.", { status: 403 });
    }
  }
  if (!env.DOOT_COLLEAGUES?.trim()) return null;

  const password = env.DOOT_CHAT_PASSWORD ?? "";
  if (password.length < MIN_PASSWORD || new Set(password).size < MIN_PASSWORD / 2) {
    return new Response(
      `This app is not set up yet. DOOT_CHAT_PASSWORD must be random and at least ${MIN_PASSWORD} characters. Try: openssl rand -base64 24`,
      { status: 503 },
    );
  }
  const [scheme, value = ""] = (h.get("authorization") ?? "").split(" ");
  if (scheme.toLowerCase() === "basic" && value) {
    const visitor = visitorOf(h, env);
    if (!budgets.guesses.has(visitor))
      return new Response("Too many wrong passwords. Wait ten minutes.", { status: 429 });
    const given = Buffer.from(value, "base64").toString("utf8");
    if (given.includes(":") && same(given.slice(given.indexOf(":") + 1), password)) return null;
    budgets.guesses.take(visitor);
  }
  return new Response("Sign in to use this app.", {
    status: 401,
    headers: { "WWW-Authenticate": 'Basic realm="Doot chat", charset="UTF-8"' },
  });
}

function same(a: string, b: string): boolean {
  const hash = (s: string) => createHash("sha256").update(s).digest();
  return timingSafeEqual(hash(a), hash(b));
}
