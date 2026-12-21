import { describe, expect, it } from "vitest";
import { ConfigError, Directory, readColleagues } from "@/lib/directory";
import { gate } from "@/lib/gate";
import { Budget, visitorOf } from "@/lib/limits";
import { pickModel } from "@/lib/model";

const one = JSON.stringify([{ id: "sam", name: "Sam", url: "https://sam.example", tokenEnv: "TOKEN_SAM" }]);
const live = { DOOT_COLLEAGUES: one, TOKEN_SAM: "abc", DOOT_CHAT_PASSWORD: "a long enough password", VERCEL: "1" };
const basic = (pw: string) => "Basic " + Buffer.from(`me:${pw}`).toString("base64");
const req = (method: string, headers: Record<string, string> = {}) => ({
  method,
  headers: new Headers({ host: "chat.example", "x-forwarded-for": "192.0.2.1", ...headers }),
});

describe("settings", () => {
  it("uses the sample colleagues when none are configured", async () => {
    const d = await Directory.load({});
    expect(d.mode).toBe("demo");
    expect(d.views().map((c) => c.name)).toEqual(["Sam Rao", "Meera Iyer", "Arjun Das"]);
    expect(JSON.stringify(d.views())).not.toMatch(/https?:|token/i);
  });

  it("reads real colleagues and takes the token from its own variable", () => {
    expect(readColleagues(live)).toEqual([
      { id: "sam", name: "Sam", role: "", url: "https://sam.example", token: "abc" },
    ]);
  });

  it.each([
    ["not json", /not valid JSON/],
    ["[]", /the list/],
    [one.replace("https:", "http:"), /must use https/],
    [one.replace("TOKEN_SAM", "my-secret-value"), /name an environment variable/],
    [one.replace("TOKEN_SAM", "MISSING"), /MISSING is not set/],
    [`[${one.slice(1, -1)},${one.slice(1, -1)}]`, /same id/],
  ])("refuses a bad list: %s", (value, message) => {
    expect(() => readColleagues({ ...live, DOOT_COLLEAGUES: value })).toThrow(message);
  });

  it("never repeats a token pasted in the wrong place", () => {
    try {
      readColleagues({ ...live, DOOT_COLLEAGUES: one.replace("TOKEN_SAM", "my-secret-value") });
      expect.unreachable();
    } catch (err) {
      expect(err).toBeInstanceOf(ConfigError);
      expect((err as Error).message).not.toContain("my-secret-value");
    }
  });

  it("picks the model from the key that is set", () => {
    expect(pickModel({})).toBeNull();
    expect(pickModel({ GEMINI_API_KEY: "k" })).toMatchObject({ modelId: "gemini-flash-lite-latest" });
    expect(pickModel({ ANTHROPIC_API_KEY: "k", DOOT_MODEL: "m" })).toMatchObject({ modelId: "m" });
    expect(() => pickModel({ DOOT_MODEL_PROVIDER: "gemini" })).toThrow(/GEMINI_API_KEY/);
  });
});

describe("who gets in", () => {
  it("leaves the demo open", () => {
    expect(gate(req("GET"), {})).toBeNull();
  });

  it.each([undefined, "short", "aaaaaaaaaaaaaaaaaaaaaaaa"])(
    "serves nothing to anyone when the password is %s",
    (DOOT_CHAT_PASSWORD) => {
      expect(gate(req("GET"), { ...live, DOOT_CHAT_PASSWORD })?.status).toBe(503);
    },
  );

  it("asks for the password and checks it", () => {
    expect(gate(req("GET"), live)?.status).toBe(401);
    expect(gate(req("GET", { authorization: basic("wrong") }), live)?.status).toBe(401);
    expect(gate(req("GET", { authorization: `Bearer ${live.DOOT_CHAT_PASSWORD}` }), live)?.status).toBe(401);
    expect(gate(req("GET", { authorization: basic(live.DOOT_CHAT_PASSWORD) }), live)).toBeNull();
  });

  it("stops someone guessing passwords without locking out anyone else", () => {
    const from = (ip: string, pw: string) =>
      gate(req("GET", { "x-forwarded-for": ip, authorization: basic(pw) }), live)?.status;
    for (let i = 0; i < 100; i++) expect(from("198.51.100.7", `guess ${i}`)).toBe(401);
    expect(from("198.51.100.7", "guess again")).toBe(429);
    expect(from("192.0.2.1", live.DOOT_CHAT_PASSWORD)).toBeUndefined();
  });

  it("refuses a post from another site, even with the password", () => {
    const post = (headers: Record<string, string>) =>
      gate(req("POST", { authorization: basic(live.DOOT_CHAT_PASSWORD), ...headers }), live);
    expect(post({ origin: "https://evil.example" })?.status).toBe(403);
    expect(post({ origin: "null" })?.status).toBe(403);
    expect(post({ "sec-fetch-site": "cross-site" })?.status).toBe(403);
    expect(post({ origin: "https://chat.example", "sec-fetch-site": "same-origin" })).toBeNull();
  });
});

describe("budgets", () => {
  it("counts per visitor and starts again after ten minutes", () => {
    const b = new Budget(3);
    const now = 1e12;
    expect([1, 2, 3, 4].map(() => b.take("a", 1, now))).toEqual([true, true, true, false]);
    expect(b.take("b", 1, now)).toBe(true);
    expect(b.take("a", 1, now + 11 * 60_000)).toBe(true);
  });

  it("counts size, not only requests", () => {
    const b = new Budget(100);
    expect(b.take("a", 90)).toBe(true);
    expect(b.take("a", 20)).toBe(false);
    expect(b.take("a", 10)).toBe(true);
  });

  it("stays fast and small however many addresses arrive", () => {
    const b = new Budget(1);
    const start = performance.now();
    for (let i = 0; i < 200_000; i++) b.take(`visitor ${i}`);
    expect(performance.now() - start).toBeLessThan(2000);
    expect((b as unknown as { seen: Map<string, unknown> }).seen.size).toBeLessThanOrEqual(5000);
  });

  it("believes X-Forwarded-For only on Vercel, and groups an IPv6 network", () => {
    const from = (ip: string, env = { VERCEL: "1" } as Record<string, string>) =>
      visitorOf(new Headers({ "x-forwarded-for": ip }), env);
    expect(from("203.0.113.9", {})).toBe(from("203.0.113.10", {}));
    expect(from("203.0.113.9, 10.0.0.1")).toBe("203.0.113.9");
    expect(from("::ffff:203.0.113.9")).toBe("203.0.113.9");
    expect(from("2001:db8:1:2:aaaa::1")).toBe(from("2001:db8:1:2:bbbb:cccc:1:2"));
    expect(from("2001:db8:1:2::1")).not.toBe(from("2001:db8:1:3::1"));
  });
});
