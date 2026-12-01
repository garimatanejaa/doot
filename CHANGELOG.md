# Changelog

Every change to Doot is recorded here, newest first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

**How to keep it up to date:** add a line under `[Unreleased]` in the same change that makes it. Use these headings: `Added`, `Changed`, `Fixed`, `Security`, `Removed`, `Docs`. Write for the owner of the service: what is different and why, not which functions moved. When you cut a release, rename `[Unreleased]` to the version and date and start a new empty `[Unreleased]`. Anything that changes a setting, a command, a limit or a rule must also be reflected in `README.md` and the docs.

## [Unreleased]

### Added
- **`doot config check [--no-folders]`** runs the same checks as startup (environment, model key, owner token, topics file) and stops, printing a one-line summary with no secret values. `--no-folders` skips only the check that topic folders exist, for machines that do not hold the notes.
- **The Fly deploy from `main` now checks the settings first** (`deploy/fly/check-config.sh`): it builds Doot, takes `[env]` from `FLY_TOML`, asks Fly for the names of the app's secrets (never the values), and runs `doot config check` with placeholders. Why: on 2026-12-02 a stale `FLY_TOML` (no `DOOT_OWNER_URL` while `DOOT_NOTIFY_URL` was set) was deployed and Doot refused to start, taking the site down for about a minute. That now fails before the deploy.
- **`deploy/fly/deploy.sh`** for deploying from your computer: check, copy `fly.local.toml` and `topics.yaml` into the GitHub variables `FLY_TOML` and `FLY_TOPICS_YAML` (no secrets), then `fly deploy` from `deploy/fly`. It keeps the automatic deploy in step with your local settings and avoids the "config file not found" error from running in the wrong folder.
- `DOOT_NOTIFY_CONTENT=true`: approval pings can now carry the question and the draft, so the owner can read a request on their phone without opening the owner page. Off by default. Only single-request pings get it (digests stay a count), only in the message body, after the output redactor (unreadable text becomes `[hidden]`), with control characters and `@`-mentions removed, cut to 300 and 1200 characters. Doot warns at startup when it is on, because whoever can read the channel can read the content; on a free ntfy.sh topic that is anyone who knows the topic name.

### Security
- **Output redactor (task 8b, `internal/redact`).** Every answer an asker receives is now scrubbed just before it is recorded as delivered and sent: auto answers, drafts the owner approves, owner-edited text, the label text and the label metadata. Cloud and API keys (AWS, GitHub, Anthropic, OpenAI, Google, Stripe, Slack tokens and webhooks), `Bearer` tokens and `Authorization` values, whole PEM private key blocks, JWTs and card numbers (13 to 19 digits, spaces or dashes allowed, only when the Luhn check passes) become `[redacted:<rule>]`. Order numbers, UUIDs, phone numbers, dates and Luhn-invalid numbers are left alone. Why: a secret pasted into a shared note could otherwise reach a colleague's agent. It is a last layer; keep secrets out of shared notes.
- **The redactor fails closed.** If it cannot scrub an answer (invalid UTF-8, over 1 MiB, an internal error, metadata of an unknown type) nothing is sent and the task fails with the usual generic message; the audit trail records `failed` with reason `redaction_failed`. This applies to owner-approved answers too.
- The audit trail records only rule names and counts (`"redactions":{"jwt":1}` on the `delivered` event), never the matched text, and source paths in the `drafted` event are scrubbed as well. A warning with the same counts is logged.

### Changed
- **Task 12 ticked (deploy), with a mock colleague.** `doot-app` runs on Fly (Singapore, Gemini, sample notes). From outside, a separate caller using the A2A Go SDK got the public card with no skills, a 401 without a token, a labeled auto answer, and an ask-mode answer the owner edited and approved (`owner_approved`). It is not truly always-on: the Fly account is a trial without a card, so the machine stops 5 minutes after each start and wakes on the next request, and waiting approvals are lost when it stops. Approval pings are on: an ask-mode question from the mock colleague sent an ntfy ping titled "Doot: approval needed" with a link to the owner page. A real colleague has not tried it yet (task 13).
- Fly config (`deploy/fly/fly.toml`) now sets `DOOT_OWNER_URL=http://127.0.0.1:8081`. Without it, setting `DOOT_NOTIFY_URL` on Fly made Doot refuse to start, because the owner page listens on `[::]:8081` (not loopback) and the notification link has no address to point to. `docs/DEPLOY-FLY.md` now shows how to set the notify URL as a secret.
- `requests.final_text` now always holds the text actually delivered (after redaction), including for owner-approved and edited answers. The raw draft stays in `draft_text` for the owner's review and is never sent.

### Docs
- **Plan: output redactor and live session context** (branch `plan/redactor-and-session-cards`, nothing built yet). Added task 8b (scrub keys, tokens, private key blocks, JWTs and Luhn-valid card numbers from every outgoing answer, fail closed) and Phase 2 tasks 14 to 19: `doot ask` client with an MCP tool, opt-in session capture, redacted session cards, owner review before publish, stale markers, signed requests. Added hard rules 7 and 8 to `CLAUDE.md` and `docs/IMPLEMENTATION.md`, and the `internal/redact` and `internal/capture` rows to the layout. Idea borrowed from Razorpay's Hive write-up.

### Added
- **Automatic deploy to Fly from `main` only** (`deploy-fly` job in `.github/workflows/ci.yml`). It runs after the tests and image checks, only for pushes (or a manual run) on `main`, in a GitHub environment named `production` limited to `main`. It deploys the exact image built in that run (`doot-fly:sha-<commit>`) with `--ha=false`, then checks the live agent card, the real home page, and 401 on `/invoke`. It is skipped until the Fly settings exist. `deploy/fly/setup-cd.sh` does the one-time setup: creates the environment, stores an app-scoped Fly deploy token (one-year expiry, never printed) as the secret `FLY_API_TOKEN`, and copies the non-secret settings into the repository variables `FLY_TOML` and `FLY_TOPICS_YAML`. Not run yet.
- **Branch previews** (`.github/workflows/preview.yml`, guide in `docs/BRANCH-PREVIEW.md`): a "Preview branch" workflow you run from the Actions tab on any branch. It builds Doot and the home page from that branch, runs them on the CI machine with sample notes and a stand-in model, and publishes a temporary `https://<random>.trycloudflare.com` address (a free Cloudflare quick tunnel, no account) for the number of minutes you choose (1 to 60). It checks the preview through the public address (real home page, card with no topics, 401 without a token, an auto answer with a label, an approval topic that waits, an unknown topic refused) and prints the address, results and a throwaway token on the run summary. Nothing is deployed to Fly; `main` stays the only real deploy. It uses no secrets and has read-only access, because this repository's logs are public.
- `deploy/preview/fakemodel`: a stand-in for the Anthropic API used only by previews. It drives the real answering loop (list the notes, read the first, reply with a canned sentence that quotes it and says it is a stand-in), listens only on loopback, and has its own tests. It is not part of the Doot image.
- **A public home page at `/`**, built with Next.js (`web/`, exported to static files and embedded in the Go binary by `internal/web`), so opening a running Doot no longer shows a 404. It explains Doot, how it works and its safety rules, shows the agent card and `/invoke` addresses (worked out in the browser from the page's own address) with a copyable example request, and checks the public agent card for an online badge. It is the same for every owner and holds no owner data, makes no requests to other sites, and loads no external scripts or fonts. Turn it off with `DOOT_HOME_PAGE=false`.
- The handler serves only `GET`/`HEAD` for `/` and the build's own `/_next/` files (no directory listings, no path tricks, 404 for everything else) with a strict Content-Security-Policy and the usual security headers. Without a built site a small fallback page is served so a plain `go run` still works.
- Both Dockerfiles build the site in a Node stage (`npm ci --ignore-scripts`) and embed it; CI has a `web` job (type-check, build, Go tests against the real export, informational `npm audit`) and both image checks now confirm the real home page and its assets are served.
- **Fly.io deployment** (not yet run on Fly): `deploy/Dockerfile.fly` (one image running the notes sync and Doot together, started as root only to fix the volume's ownership and then run as uid 65532), `deploy/fly/fly.toml` (one always-on 256 MB machine, a 1 GB volume at `/data`, HTTPS agent endpoint on 8080 with a health check on the agent card, the owner page on 8081 reachable only through `fly proxy`), `deploy/fly/setup.sh` (guided setup: asks for settings, takes secrets silently and sends them to Fly on standard input, runs `fly apps create`, `fly volumes create`, `fly secrets import --stage` and `fly deploy --ha=false` after confirmation), `deploy/fly/doot-admin` (runs Doot commands as the service user over `fly ssh console`), and `docs/DEPLOY-FLY.md`.
- CI builds the Fly image, starts it against an empty root-owned volume with a local git repository standing in for the notes, and checks the sync, the non-root user, the admin helper, the public card and the 401 on `/invoke`; on `main` it publishes `ghcr.io/garimatanejaa/doot-fly`.
- **GitHub Actions workflow** (`.github/workflows/ci.yml`): formatting, vet, tests with the race detector, the notes-sync test and the compose check on every push and pull request; builds the Docker image and starts it read-only as non-root, waiting for its health check and checking the public card and the 401 on `/invoke`; on `main` and version tags publishes the image to `ghcr.io/garimatanejaa/doot` for amd64 and arm64. Pull requests never publish. Not run yet.
- **Deployment files** (task 12, not yet run on a real host): a hardened `deploy/Dockerfile` (multi-stage, non-root distroless image), `deploy/docker-compose.yml` running Doot, a read-only notes-sync service and Tailscale (public https address through Funnel for the agent endpoint only; the owner page stays on your tailnet), `deploy/env.example`, `deploy/topics.example.yaml`, `deploy/backup.sh` and `.dockerignore`.
- `deploy/notes-sync/sync.sh` clones or fetches a git repository read-only with a token passed through a credential helper (never in the URL), mirrors it exactly, and sets each note's modified time to its last commit date so answers show real edit dates. `test-sync.sh` tests it against a temporary repository.
- `doot healthcheck`: succeeds only if the local service serves its agent card with a 200, with a 3 second limit. The production image has no shell, so Docker's health check uses it.
- `docs/DEPLOY.md`: choosing a machine, accounts and keys, step-by-step setup, verification, troubleshooting, backup and restore, and security notes.
- `docs/INTEGRATION.md`: a setup and working guide for two people and their agents. Owner-side steps with checks, the asker-side protocol with real request and response examples, rules for the asking agent, a working-agreement checklist, recipes (after an on-call shift, any project, onboarding) and troubleshooting.
- `docs/NOTES-GUIDE.md`: how to write notes Doot can answer from (what Doot reads, topic design, writing rules, what must never be shared), templates for project status, decisions, on-call handoffs, incidents, runbooks and FAQs, an after-on-call checklist, and rules for AI agents that write notes.
- README sections "Topics and notes: what to maintain" and "Working with a colleague's agent".
- A sample `testdata/notes/decisions/example.md`, and a test that `topics.example.yaml` loads as it is.
- **Gemini as a second model provider.** `DOOT_MODEL_PROVIDER=gemini` with `GEMINI_API_KEY` (a free key from Google AI Studio works for trying it out). `DOOT_MODEL` optionally picks the model. Anthropic stays the default.
- Startup warning when Gemini is selected: on Google's free tier, submitted content may be used to improve Google products and reviewed by people, so use it only with sample or non-sensitive notes.
- The live smoke test (`internal/agent/live_test.go`) now works for either provider.
- Provider status labels in model errors, such as `status 429 RESOURCE_EXHAUSTED`, shown only when the label is a plain uppercase word. Free text from the provider is still hidden.
- `docs/HLD.md` (high-level design), `docs/LLD.md` (low-level design) and this file.

### Changed
- Hard rule 1 in `docs/IMPLEMENTATION.md` now says unknown callers see the agent card and, unless disabled, the generic public home page.
- The Dockerfile cross-compiles on the build machine (`--platform=$BUILDPLATFORM`), so the arm64 image needs no emulation. The compose file now pulls the published image by default (`DOOT_IMAGE` overrides it; `--build` still builds locally).
- `topics.example.yaml` now works as it is after copying (both topics point at sample notes in this repository) and explains each field.
- The answering loop is now one provider-neutral piece (`internal/agent/agent.go`) with thin Anthropic and Gemini backends. All the safety rules (topic pinning, notes tools only, sources from real reads, the no-source fallback, turn limit, deadline) live in the shared loop.
- Default Gemini model is `gemini-flash-lite-latest`. `gemini-2.5-flash` and `gemini-2.5-flash-lite` are no longer offered to new Google accounts.
- Added the Google Gen AI SDK (`google.golang.org/genai`) to the Stack in `docs/IMPLEMENTATION.md`.
- README rewritten: About, how it stays safe, status, setup, settings table, Gemini privacy note.

### Fixed
- `fly deploy` failed with `could not read file topics.yaml` when run from the repository root: Fly resolves the `[[files]]` path from the folder it runs in, not from the config file's folder. The deploy commands in the docs now run from `deploy/fly`.
- `deploy/notes-sync/sync.sh` reported "notes synced" after a failed clone or fetch when running in its normal loop (the shell's exit-on-error is off inside an `if`, so the failure was ignored). Every step now reports failure explicitly, the log says "notes sync failed; keeping the last copy", and the loop mode has regression tests (`SYNC_LOOPS=n` runs n rounds for testing).
- The CI check of the Fly image failed because git refused to read the stand-in notes repository, which belonged to the runner's user and not the container's. The test repository now belongs to uid 65532.
- Gemini requests failed with 404 because the SDK defaults to API version `v1`, where the `-latest` model names do not exist. Requests now use `v1beta`.
- The model was shown a required `topic` argument it could not know, so every note read was refused. The tools the model sees now take only a `path`; the server fills in the topic it pinned. The model can no longer even attempt another topic.

## [0.1.0] - 2026-11-29

First working version of the Phase 1 backend (tasks 1 to 11 in `docs/TASKS.md`). Tested with fakes; first live run against a real model came afterwards (see Unreleased).

### Added
- **Notes access.** A read-only MCP server over a topic's notes folder with two tools, `list_notes` and `read_note`. The reader rejects `..`, absolute paths, null bytes, hidden files, files that are not `.md` or `.txt`, escaping symlinks and oversized files (256 KiB). Errors never contain paths or outside content.
- **Topic config.** `topics.yaml` lists topics with a folder and a mode (`auto`, `ask`, `never`). Unknown keys, bad names, duplicates, missing folders and missing modes stop start-up with every problem listed.
- **A2A server.** Public agent card at `/.well-known/agent-card.json` (no skills, no topics) and a JSON-RPC endpoint at `/invoke`.
- **Caller authentication.** Bearer tokens (32 random bytes), stored only as SHA-256 hashes, looked up in constant time. Unknown, malformed and revoked tokens all get the same 401.
- **SQLite store** with embedded migrations for callers and their topics, and the `doot caller add|list|revoke` commands (the token is printed once).
- **Request limits:** 1 MiB body, 2000-character question, per-caller new-question rate limit (`DOOT_RATE_PER_HOUR`, default 30, answered with 429 and `Retry-After`), and server read-header, read, write and idle timeouts.
- **Bounded task store:** tasks expire after 24 hours idle, at most 100 per caller (oldest finished task evicted, open tasks never), isolated per caller. A refused task costs no model call.
- **Answering agent** using the Anthropic API (default model `claude-sonnet-5-5`): a tool loop over the notes server pinned to one topic, sources taken from notes actually read, a fixed "could not find" reply when nothing was read, a turn limit and a 90 second total deadline that must stay under the write timeout (checked at start-up).
- **Policy gate.** Unknown or revoked callers, unlisted topics and topics a caller was not granted all mean `never`. Revocation takes effect immediately.
- **Per-caller skills** on the extended agent card: each known caller sees only the topics they may ask about.
- **Request flow by mode.** `auto` answers at once; `never` rejects; `ask` returns `input-required` immediately and the asker collects the result later with a follow-up message on the same task.
- **Answer labels**, added in code: "From <owner>'s agent", the source files with updated dates, "Not verified by <owner>" or "Reviewed and approved by <owner>", and a line saying it is information from notes, not a commitment. The same data is in `artifact.metadata["label"]`. Look-alike labels and "approved by" claims in answer text are removed. An answer with no sources is never described as based on notes. `DOOT_OWNER_NAME` is required.
- **Owner approval page** on its own listener (`DOOT_OWNER_ADDR`, loopback by default): list, review, approve as drafted, edit then approve, or reject. HTTP Basic auth with `DOOT_OWNER_TOKEN` (at least 32 characters), per-request CSRF tokens, escaped output and a strict content security policy.
- **Owner notifications:** an optional webhook ping when a draft is waiting (`DOOT_NOTIFY_URL`, `DOOT_NOTIFY_FORMAT`, `DOOT_NOTIFY_DETAILS`, `DOOT_OWNER_URL`). The ping holds a link and never the question or the draft. It retries, never follows redirects, and a burst becomes one digest.
- **Audit log** in SQLite: a request row plus an append-only trail (`received`, `mode_decided`, `drafted`, `queued`, `approved`, `edited`, `rejected`, `failed`, `delivered`). Database triggers refuse any update or delete of audit rows. Records are written before acting, so nothing unrecorded is delivered. `doot audit export` writes JSON lines or CSV (spreadsheet formulas defused) with no tokens or hashes.
- Optional live smoke test against the real model, skipped unless `DOOT_LIVE_TEST=1` and the key are set.

### Security
- Default deny everywhere; refusals look identical so topics cannot be probed.
- Secrets (model keys, owner token, webhook URL) come from the environment, are redacted if printed, and are never logged or echoed in errors.
- Notes, questions and follow-up text are treated as data, never as instructions; the topic is read only from message metadata.

### Changed
- Go 1.26 is required by the A2A SDK; the Dockerfile and the Stack line in the docs were updated to match.
- Dependencies added: A2A SDK `a2a-go/v2` v2.9.0, MCP SDK `go-sdk` v1.6.0, Anthropic SDK `anthropic-sdk-go` v1.84.0, `gopkg.in/yaml.v3` (strict YAML decoding), `modernc.org/sqlite` (pure-Go SQLite).

### Known gaps
- Tasks, the approval queue and rate-limit counters are in memory and are lost on restart; run one instance only.
- Requests refused before the executor (bad token, too large, rate limited) are logged without content but are not in the audit trail.
- No pruning of old audit rows; no notes sync from a private git repo; deployment (task 12) and the real-colleague trial (task 13) are not done.
