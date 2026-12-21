import { createAnthropic } from "@ai-sdk/anthropic";
import { createGoogle } from "@ai-sdk/google";
import type { LanguageModel } from "ai";
import { ConfigError } from "./directory";

type Env = Record<string, string | undefined>;

/**
 * The model that decides whom to ask, using the same variables as the Doot server.
 * Returns null when no key is set, which is fine for the demo only.
 */
export function pickModel(env: Env = process.env): LanguageModel | null {
  const provider =
    env.DOOT_MODEL_PROVIDER || (env.ANTHROPIC_API_KEY ? "anthropic" : env.GEMINI_API_KEY ? "gemini" : "");
  switch (provider) {
    case "":
      return null;
    case "anthropic":
      if (!env.ANTHROPIC_API_KEY) throw new ConfigError("ANTHROPIC_API_KEY is not set.");
      return createAnthropic({ apiKey: env.ANTHROPIC_API_KEY })(env.DOOT_MODEL || "claude-sonnet-5-5");
    case "gemini":
      if (!env.GEMINI_API_KEY) throw new ConfigError("GEMINI_API_KEY is not set.");
      return createGoogle({ apiKey: env.GEMINI_API_KEY })(env.DOOT_MODEL || "gemini-flash-lite-latest");
    default:
      throw new ConfigError("DOOT_MODEL_PROVIDER must be anthropic or gemini.");
  }
}
