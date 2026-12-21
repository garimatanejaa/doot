import { z } from "zod";
import { Directory } from "@/lib/directory";
import { DootError } from "@/lib/doot-client";
import { decisionsSchema, handleJson, problem } from "@/lib/http";

export const maxDuration = 60;

const body = z.object({
  colleague: z.string().max(32),
  topic: z.string().max(64),
  taskId: z.string().max(128),
  demoDecisions: decisionsSchema,
});

/** Looks again at a waiting question. No model is involved, so the page can do this on a timer. */
export function POST(req: Request) {
  return handleJson("check", req, body, async ({ colleague, topic, taskId, demoDecisions }) => {
    const directory = await Directory.load(process.env, demoDecisions);
    try {
      return Response.json(await directory.clientFor(colleague, topic).check(topic, taskId, req.signal));
    } catch (err) {
      if (err instanceof DootError) return problem(502, err.message);
      throw err;
    }
  });
}
