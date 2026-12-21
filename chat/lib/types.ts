// Shapes shared by the server and the browser. No secrets belong here.

export type AskState = "completed" | "waiting" | "rejected" | "failed";

export type Source = {
  path: string;
  updatedAt: string;
  stale: boolean;
  supersededBy?: string;
};

/** One reply from a colleague's Doot, or the state of a question still open. */
export type AskResult = {
  state: AskState;
  colleague: string; // id
  colleagueName: string;
  topic: string;
  taskId: string;
  answer: string;
  label: string;
  verification: "not_verified" | "owner_approved" | "";
  grounded: boolean;
  sources: Source[];
  /** A short reason when there is no answer. Cleaned, but still the server's words. */
  status: string;
};

export type Topic = { id: string; description: string };

/** What the browser may know about a colleague: no address, no token. */
export type ColleagueView = {
  id: string;
  name: string;
  role: string;
  online: boolean;
  problem?: string;
  topics: Topic[];
};

export type DemoDecision = { verdict: "approved" | "rejected"; text?: string };
export type DemoDecisions = Record<string, DemoDecision>;

export type Setup = {
  mode: "demo" | "live";
  model: "scripted" | "ai";
  colleagues: ColleagueView[];
};
