import { z } from "zod";
import { DootClient, DootError, checkBaseUrl, type Colleague } from "./doot-client";
import { DEMO_TOKEN, demoFetch, demoUrl } from "./demo/doot";
import { owners } from "./demo/notes";
import type { ColleagueView, DemoDecisions } from "./types";

// Who can be asked. Set DOOT_COLLEAGUES to ask real people; without it the app serves the
// sample colleagues. Tokens are read here, on the server, and never reach the browser or the model.

const entry = z.strictObject({
  id: z.string().regex(/^[a-z0-9][a-z0-9-]{0,31}$/, "use lowercase letters, digits and -"),
  name: z.string().trim().min(1).max(64),
  role: z.string().trim().max(64).default(""),
  url: z.string(),
  tokenEnv: z.string().regex(/^[A-Z][A-Z0-9_]*$/, "name an environment variable, not the token itself"),
});

/** A setting is wrong. The message names the setting and never holds its value. */
export class ConfigError extends Error {}

export function readColleagues(env: Record<string, string | undefined>): Colleague[] | null {
  const raw = env.DOOT_COLLEAGUES?.trim();
  if (!raw) return null;
  let json: unknown;
  try {
    json = JSON.parse(raw);
  } catch {
    throw new ConfigError("DOOT_COLLEAGUES is not valid JSON.");
  }
  const parsed = z.array(entry).min(1).max(20).safeParse(json);
  if (!parsed.success) {
    const issue = parsed.error.issues[0];
    throw new ConfigError(`DOOT_COLLEAGUES: ${issue.path.join(".") || "the list"}: ${issue.message}`);
  }
  if (new Set(parsed.data.map((c) => c.id)).size !== parsed.data.length) {
    throw new ConfigError("DOOT_COLLEAGUES: two colleagues have the same id.");
  }
  return parsed.data.map(({ tokenEnv, ...c }) => {
    const token = env[tokenEnv];
    if (!token) throw new ConfigError(`${tokenEnv} is not set (the token for ${c.id}).`);
    try {
      checkBaseUrl(c.url);
    } catch (err) {
      throw new ConfigError(`DOOT_COLLEAGUES: ${c.id}: ${(err as Error).message}`);
    }
    return { ...c, token };
  });
}

type Entry = { who: Colleague; client?: DootClient; view: ColleagueView };

/** The colleagues for one request, with a connected client for each one that is online. */
export class Directory {
  private constructor(
    readonly mode: "demo" | "live",
    private readonly entries: Entry[],
  ) {}

  static async load(
    env: Record<string, string | undefined> = process.env,
    decisions: DemoDecisions = {},
  ): Promise<Directory> {
    const real = readColleagues(env);
    if (real) return new Directory("live", await Promise.all(real.map((who) => cachedConnect(who))));
    const net = demoFetch(decisions);
    const sample = owners.map((o) => ({ id: o.id, name: o.name, role: o.role, url: demoUrl(o.id), token: DEMO_TOKEN }));
    return new Directory("demo", await Promise.all(sample.map((who) => connect(who, net))));
  }

  views(): ColleagueView[] {
    return this.entries.map((e) => e.view);
  }

  /** The client to ask, but only for a topic this person shares with you. */
  clientFor(id: string, topic: string): DootClient {
    const e = this.entries.find((x) => x.who.id === id);
    if (!e) throw new DootError("There is no colleague with that id.");
    if (!e.client) throw new DootError(e.view.problem ?? "Their Doot is not reachable right now.");
    if (!e.view.topics.some((t) => t.id === topic))
      throw new DootError(`${e.who.name} does not share that topic with you.`);
    return e.client;
  }
}

async function connect(who: Colleague, fetchImpl?: typeof fetch): Promise<Entry> {
  const { id, name, role } = who;
  try {
    const client = await DootClient.connect(who, fetchImpl);
    return { who, client, view: { id, name, role, online: true, topics: await client.topics() } };
  } catch (err) {
    return {
      who,
      view: {
        id,
        name,
        role,
        online: false,
        topics: [],
        problem: err instanceof DootError ? err.message : "Their Doot is not reachable right now.",
      },
    };
  }
}

// Real colleagues are looked up at most once a minute; one that failed, every 10 seconds.
const cache = new Map<string, { until: number; entry: Promise<Entry> }>();

function cachedConnect(who: Colleague): Promise<Entry> {
  const key = JSON.stringify(who);
  const hit = cache.get(key);
  if (hit && hit.until > Date.now()) return hit.entry;
  const slot = { until: Date.now() + 60_000, entry: connect(who) };
  cache.set(key, slot);
  void slot.entry.then((e) => {
    if (!e.client) slot.until = Date.now() + 10_000;
  });
  return slot.entry;
}
