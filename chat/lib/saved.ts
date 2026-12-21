import type { DootMessage, ReviewMode } from "./agent";
import type { AskResult, DemoDecisions } from "./types";

// Keeps the open chat in this browser, because an approval can take hours to arrive.
// "New chat" clears it. Storage can be missing or full, and then the chat simply is not kept.

const KEY = "doot-chat-2";

type Saved = {
  messages: DootMessage[];
  decisions: DemoDecisions;
  later: Record<string, AskResult>;
  review: ReviewMode;
};

export function load(): Saved | null {
  try {
    const s = JSON.parse(localStorage.getItem(KEY) ?? "null");
    return s && Array.isArray(s.messages)
      ? {
          messages: s.messages,
          decisions: s.decisions ?? {},
          later: s.later ?? {},
          review: s.review === "always" ? "always" : "after-reply",
        }
      : null;
  } catch {
    return null;
  }
}

export function save(s: Saved): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(s));
  } catch {
    // Private mode or a full disk: carry on without saving.
  }
}

export function forget(): void {
  try {
    localStorage.removeItem(KEY);
  } catch {
    // Nothing was kept.
  }
}
