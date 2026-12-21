import { describe, expect, it } from "vitest";
import { ConfigError, Directory, readColleagues } from "@/lib/directory";
import { gate } from "@/lib/gate";
import { allow } from "@/lib/limits";
import { pickModel } from "@/lib/model";

const one = JSON.stringify([{ id: "sam", name: "Sam", url: "https://sam.example", tokenEnv: "TOKEN_SAM" }]);
const live = { DOOT_COLLEAGUES: one, TOKEN_SAM: "abc", DOOT_CHAT_PASSWORD: "a long enough password" };
const basic = (pw: string) => "Basic " + Buffer.from(`me:${pw}`).toString("base64");
const get = { method: "GET", host: "chat.example", origin: null, authorization: null };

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
    expect(gate(get, {})).toBeNull();
  });

  it("serves nothing with real colleagues and no strong password", () => {
    expect(gate(get, { ...live, DOOT_CHAT_PASSWORD: undefined })?.status).toBe(503);
    expect(gate(get, { ...live, DOOT_CHAT_PASSWORD: "short" })?.status).toBe(503);
  });

  it("asks for the password and checks it", () => {
    expect(gate(get, live)?.status).toBe(401);
    expect(gate({ ...get, authorization: basic("wrong") }, live)?.status).toBe(401);
    expect(gate({ ...get, authorization: `Bearer ${live.DOOT_CHAT_PASSWORD}` }, live)?.status).toBe(401);
    expect(gate({ ...get, authorization: basic(live.DOOT_CHAT_PASSWORD) }, live)).toBeNull();
  });

  it("refuses a post from another site, even with the password", () => {
    const post = { ...get, method: "POST", authorization: basic(live.DOOT_CHAT_PASSWORD) };
    expect(gate({ ...post, origin: "https://evil.example" }, live)?.status).toBe(403);
    expect(gate({ ...post, origin: "null" }, live)?.status).toBe(403);
    expect(gate({ ...post, origin: "https://chat.example" }, live)).toBeNull();
  });

  it("slows down one visitor without stopping the others", () => {
    const now = 1e12;
    for (let i = 0; i < 30; i++) expect(allow("chat", "a", now)).toBe(true);
    expect(allow("chat", "a", now)).toBe(false);
    expect(allow("chat", "b", now)).toBe(true);
    expect(allow("chat", "a", now + 11 * 60_000)).toBe(true);
  });
});
