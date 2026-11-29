# Doot's home page

The public page that Doot serves at `/`. It is a [Next.js](https://nextjs.org) site exported to static files, so **nothing runs Node in production**: the files are embedded in the Go binary (`internal/web`) and served by Doot itself.

What the page does:

- Explains what Doot is, how it works and how it stays safe, in general terms.
- Works out its own address in the browser and shows the agent card and `/invoke` addresses with a ready-made example request.
- Reads the public agent card to show whether the agent is online.

It shows **nothing about the owner**: no name, no topics, no notes, no settings. It makes no requests except its own files and the agent card, loads no fonts, scripts or images from elsewhere, and has no tracking.

## Working on it

Needs Node 22 or newer.

```
cd web
npm ci --ignore-scripts      # exact versions from package-lock.json, no install scripts
npm run dev                  # http://localhost:3000 (the status badge will say "offline": no Doot behind it)
npm run typecheck
npm run build                # writes web/out
npm run build:embed          # builds, then copies the export into ../internal/web/dist
```

After `build:embed`, `go run ./cmd/doot` serves your build at `/`. Without it, Doot serves a small built-in fallback page, so a plain checkout still works. `internal/web/dist/` is not committed (only `.gitkeep`); the Docker builds and CI build it fresh.

## Rules for changes

- Keep it static and generic. Do not add anything specific to one owner, and do not fetch anything except same-origin files.
- Keep dependencies minimal and pinned (`--save-exact`, committed `package-lock.json`); install with `--ignore-scripts`. Every new package becomes part of what builds a security-sensitive service.
- The Go handler sets a strict Content-Security-Policy (`default-src 'none'`, scripts and styles from itself, `connect-src 'self'`). A change that needs more must be a deliberate change there too.
- Record the change in `CHANGELOG.md`.
