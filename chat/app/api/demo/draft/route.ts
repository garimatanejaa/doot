import { demoDraft } from "@/lib/demo/doot";
import { problem } from "@/lib/http";

/**
 * The draft a sample owner is looking at. Only the demo has this: a real Doot shows the
 * draft on the owner's private page and never to the person asking.
 */
export function GET(req: Request) {
  if (process.env.DOOT_COLLEAGUES?.trim()) return problem(404, "Not found.");
  const draft = demoDraft(new URL(req.url).searchParams.get("task") ?? "");
  return draft ? Response.json(draft) : problem(404, "Not found.");
}
