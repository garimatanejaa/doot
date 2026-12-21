import { NextResponse, type NextRequest } from "next/server";
import { gate } from "./lib/gate";

export function proxy(req: NextRequest) {
  return gate(req, process.env) ?? NextResponse.next();
}

export const config = { matcher: "/((?!_next/static|icon.svg).*)" };
