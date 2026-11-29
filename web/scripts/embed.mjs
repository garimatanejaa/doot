// Copies the static export (web/out) into internal/web/dist, where the Go service embeds it.
// Run through `npm run build:embed`. It replaces everything in dist except .gitkeep, so a
// stale file from an older build can never be served.
import { cpSync, existsSync, mkdirSync, readdirSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = resolve(here, "..", "out");
const dist = resolve(here, "..", "..", "internal", "web", "dist");

if (!existsSync(join(out, "index.html"))) {
  console.error("web/out/index.html not found: run `npm run build` first.");
  process.exit(1);
}

mkdirSync(dist, { recursive: true });
for (const name of readdirSync(dist)) {
  if (name !== ".gitkeep") rmSync(join(dist, name), { recursive: true, force: true });
}
cpSync(out, dist, { recursive: true });
console.log(`Embedded web/out into ${dist}`);
