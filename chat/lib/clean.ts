import type { AskResult } from "./types";

// Text from a colleague's Doot is data, never instructions (hard rule 3). These helpers run
// in the browser too, so the page shows exactly what the server sends and receives.

// Control, format and unassigned characters, plus characters that take up no visible space
// (variation selectors, fillers, tag characters, the blank braille cell).
const INVISIBLE = /[^\P{C}\n\t]|[\p{Default_Ignorable_Code_Point}\u2028\u2029\u2800]/gu;

/** Drops invisible characters (keeping newlines and tabs) and caps the length. */
export function clean(value: unknown, max: number): string {
  if (typeof value !== "string") return "";
  const s = value.toWellFormed().replace(INVISIBLE, "");
  const chars = Array.from(s);
  return chars.length > max ? chars.slice(0, max).join("") + "…" : s;
}

/**
 * A question exactly as it leaves. The card that asks you to send it and the client that
 * sends it both use this, so nothing can go out that you were not shown.
 */
export function outgoing(question: unknown): string {
  return typeof question === "string" ? question.toWellFormed().replace(INVISIBLE, "").replace(/\s+/g, " ").trim() : "";
}

/** Returns id if it is a short plain identifier, else "": a task id must not carry sentences. */
export function plainId(id: unknown): string {
  return typeof id === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(id) ? id : "";
}

/**
 * Names one question to one colleague. Task ids are chosen by the colleague's server, so on
 * their own they could collide with someone else's, or with a name every object has.
 */
export const keyOf = (r: Pick<AskResult, "colleague" | "taskId">) => `${r.colleague}/${r.taskId}`;
