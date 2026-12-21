// Guards for the public demo. They live in memory, so each server instance counts alone: set
// a spending limit with your model provider as well.

const WINDOW_MS = 10 * 60_000;
const MAX_KEYS = 5000;

/** Counts something per key in ten-minute windows, in a fixed amount of memory. */
export class Budget {
  private readonly seen = new Map<string, { until: number; used: number }>();
  constructor(readonly limit: number) {}

  /** Whether the key has room for amount, without using it up. */
  has(key: string, amount = 1, now = Date.now()): boolean {
    const c = this.seen.get(key);
    return (c && c.until > now ? c.used : 0) + amount <= this.limit;
  }

  /** Uses up amount if there is room for it, and says whether there was. */
  take(key: string, amount = 1, now = Date.now()): boolean {
    if (!this.has(key, amount, now)) return false;
    const c = this.seen.get(key);
    if (c && c.until > now) {
      c.used += amount;
      return true;
    }
    this.seen.delete(key);
    // Full: forget the oldest key. That costs the same however many addresses someone has.
    if (this.seen.size >= MAX_KEYS) this.seen.delete(this.seen.keys().next().value!);
    this.seen.set(key, { until: now + WINDOW_MS, used: amount });
    return true;
  }
}

export const budgets = {
  chat: new Budget(30),
  /** Looking again at a waiting question. No model is involved and the page does it on a timer. */
  check: new Budget(300),
  /** Characters one visitor may send to a paid model. */
  visitorChars: new Budget(150_000),
  /** Characters everyone together may send to a paid model. After that the demo uses its script. */
  allChars: new Budget(1_000_000),
  /** Wrong passwords. */
  guesses: new Budget(100),
};

/**
 * Who is asking. Vercel overwrites X-Forwarded-For, so it can be trusted there. Anywhere else
 * a visitor could write their own, so everyone counts as one.
 */
export function visitorOf(headers: Headers, env: Record<string, string | undefined> = process.env): string {
  if (!env.VERCEL) return "everyone";
  const ip = headers.get("x-forwarded-for")?.split(",")[0].trim().toLowerCase() ?? "";
  const v4 = /(?:^|:)(\d{1,3}(?:\.\d{1,3}){3})$/.exec(ip);
  if (v4) return v4[1];
  // One home or server usually has a whole /64 of IPv6 addresses.
  const groups = ip.split("::")[0].split(":").filter(Boolean);
  return ip ? [...groups, "0", "0", "0", "0"].slice(0, 4).join(":").slice(0, 40) : "unknown";
}
