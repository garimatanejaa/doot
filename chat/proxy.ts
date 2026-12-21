import { NextResponse, type NextRequest } from "next/server";
import { gate } from "./lib/gate";

export function proxy(req: NextRequest) {
  return (
    gate(
      {
        method: req.method,
        host: req.headers.get("host"),
        origin: req.headers.get("origin"),
        authorization: req.headers.get("authorization"),
      },
      process.env,
    ) ?? NextResponse.next()
  );
}

export const config = { matcher: "/((?!_next/static|icon.svg).*)" };
