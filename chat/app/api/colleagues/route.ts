import { Directory } from "@/lib/directory";
import { guard } from "@/lib/http";
import { pickModel } from "@/lib/model";
import type { Setup } from "@/lib/types";

export const dynamic = "force-dynamic";

export function GET(req: Request) {
  return guard(req, async () => {
    const directory = await Directory.load();
    const setup: Setup = {
      mode: directory.mode,
      model: pickModel() ? "ai" : "scripted",
      colleagues: directory.views(),
    };
    return Response.json(setup, { headers: { "Cache-Control": "no-store" } });
  });
}
