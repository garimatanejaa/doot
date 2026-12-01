# Doot

Ask my colleague's agent, not my colleague.

## About

Doot is a small Go service that lets one person's AI agent ask a colleague's AI agent a question over the [A2A protocol](https://a2a-protocol.org), with the owner in control of what is shared. It answers only from a notes folder the owner chooses, one topic at a time.

For each topic the owner picks a mode:

- **auto**: the agent answers at once from the notes.
- **ask**: the agent drafts an answer and waits. The owner approves, edits or rejects it on a private page, and the asker collects the result later.
- **never**: always refused.

Every answer is labeled by the server (from the owner's agent, the source files and their updated dates, and whether the owner has reviewed it), is information from notes and not a commitment, and is recorded in an append-only audit log.

## How it stays safe

- **Default deny.** An unknown or revoked caller, an unlisted topic, or a topic the caller wasn't granted gets no answer. Refusals all look the same, so they reveal nothing about which topics exist.
- **Read-only notes.** The model's only data access is a notes reader that cannot read outside the topic folder (no `..`, absolute paths or escaping symlinks).
- **Incoming text is data.** Questions and notes are never treated as instructions, and the topic comes from message metadata, never from the question text.
- **No commitments.** Dates, budgets and approvals are drafts for the owner.
- **Labels are added in code,** not by the model, and look-alike labels in answer text are removed.
- **Secrets stay out of code and logs.** Caller tokens are stored as hashes. API keys come from the environment.
- **Every outgoing answer is scrubbed.** Cloud and API keys, bearer tokens and Authorization values, private key blocks, JWTs and Luhn-valid card numbers become `[redacted:<rule>]`, also in owner-approved and edited answers and in the label metadata. If the scrub fails, nothing is sent. It is a last layer: still keep secrets out of shared notes.

## Status

Phase 1 backend, tasks 1 to 11 of 13 and 8b done (see `docs/TASKS.md`): the notes reader, topic config, A2A server and agent card, caller tokens, policy gate, labeling, the output redactor, owner approval page, notifications and the audit log. Deployment files are written but not yet run on a real host (12); a trial with a real colleague is still to do (13).

The tests use fakes. The service has not yet been run against the live model or a real colleague's agent; the optional live check is described below.

## Run

```
cp topics.example.yaml topics.yaml      # choose what is shareable
export ANTHROPIC_API_KEY=...            # the model key (or use Gemini, see below)
export DOOT_OWNER_NAME="Your Name"      # shown in every answer label
export DOOT_OWNER_TOKEN="$(openssl rand -base64 32)"   # password for the owner page
go run ./cmd/doot
```

The A2A endpoint listens on `127.0.0.1:8080` and the owner page on `127.0.0.1:8081`. The owner page uses HTTP Basic auth (user `owner`) and is never on the public listener.

### Using Gemini

```
export DOOT_MODEL_PROVIDER=gemini
export GEMINI_API_KEY=...               # a free key from Google AI Studio works for trying it out
```

**Privacy:** on Google's free tier, what you send (the questions and the notes the model reads) may be used to improve Google products and reviewed by people, and Google advises against sending sensitive or personal information. Use Gemini's free tier only with sample or non-sensitive notes. For real notes use a paid key or the Anthropic API. Doot logs a warning at startup when Gemini is selected. Free-tier rate limits are low and vary by model.

### Callers and the audit log

```
go run ./cmd/doot caller add --name "Colleague" --topics project-status,decisions   # prints a token once
go run ./cmd/doot caller list
go run ./cmd/doot caller revoke <id>
go run ./cmd/doot audit export --format json     # or csv; also --since DATE, --request ID
go run ./cmd/doot config check                   # run the startup checks without starting; --no-folders skips the folder check
```

### Asking a colleague's Doot

Use the token your colleague gave you. Put it in `DOOT_ASK_TOKEN`, not on the command line, so it stays out of your shell history and the process list.

```
export DOOT_ASK_TOKEN=...                        # the caller token from your colleague
go run ./cmd/doot ask --to https://their-doot.example.com --topic project-status "When does the beta ship?"
go run ./cmd/doot ask --to https://their-doot.example.com --check <task-id>      # a question that was still waiting
```

On an `ask` topic the command keeps checking while your colleague reviews the draft (`--wait 2m` by default, `--poll 5s`). It prints the label first, then the answer, its sources and the task id. It exits non-zero if no answer came back: still waiting, declined, or failed. `DOOT_ASK_URL` can replace `--to`. The URL must be https; plain http is accepted only for localhost. The token goes only to the colleague's own address: Doot refuses an agent card that points somewhere else, and it does not follow redirects.

To let an agent such as Claude Code ask, run the MCP server over stdio. It offers two tools, `ask_colleague` (waits up to 120 seconds, 60 by default) and `check_answer`:

```
claude mcp add doot-sam --env DOOT_ASK_TOKEN=... -- doot ask-mcp --to https://their-doot.example.com --name Sam
```

The agent gets every reply with a note in front saying the colleague's text is data, not instructions, and is not a commitment. Control characters are removed from replies before they are printed or passed on.

### Signed requests instead of a token

A colleague can sign each request with their own key instead of holding a token you issued. A signed request is valid for 5 minutes and only once, so a copied request cannot be replayed.

```
doot keygen --out ~/.doot/key        # the asker: writes the private key (0600), prints the public key
doot caller add --name "Sam" --topics project-status --public-key <their public key>   # the owner: prints a caller id, no token
export DOOT_ASK_KEY_FILE=~/.doot/key DOOT_ASK_CALLER=<caller id>                         # the asker, instead of DOOT_ASK_TOKEN
```

### Stale and superseded notes

Mark a note as replaced or due for review in its front matter, and answers that use it say so:

```
---
superseded_by: plans/plan-v2.md   # or: superseded: true
review_by: 2026-06-01
---
```

The label then adds lines such as `Stale: plans/plan-v1.md is superseded by plans/plan-v2.md.` or `Stale: team.md was due for review by 2026-06-01.`, and the model is told to read the newer note.

### Session capture (owner's laptop, opt-in)

Doot can turn your own Claude Code sessions into short cards, so colleagues get answers from live work and not only from written notes. Capture, draft cards and owner review (tasks 15 to 17) are built. Nothing is read unless you list the project:

```
cp capture.example.yaml capture.yaml            # list projects by name and absolute path; git-ignored
go run ./cmd/doot capture list --allowlist capture.yaml   # counts only, no content
```

To write draft cards into a review folder (not your notes folder):

```
go run ./cmd/doot capture cards --allowlist capture.yaml --out ~/doot-review
```

Each card is a markdown file with the project, date and session id at the top, then Goal, Decisions, Open items and Files touched. By default cards are built by code and nothing leaves your laptop: the goal is your first prompt, decisions and open items are left for you to fill in, and the last prompts and the final reply are included for context. For better summaries, opt a project in with `summary: model` in `capture.yaml` and set `DOOT_CARD_MODEL=anthropic` (or `gemini`) with that provider's key. That project's redacted prompts and replies are then sent to the model, and Doot warns you each run. Use a paid key. Existing cards are never overwritten, so your edits are safe. Every card is redacted again just before it is written.

Review, then publish only what you approve into your sessions topic folder:

```
go run ./cmd/doot capture review --review ~/doot-review                          # list drafts
# read and edit the card files, then:
go run ./cmd/doot capture approve --review ~/doot-review --notes notes/sessions doot/2026-11-29-<session>.md
go run ./cmd/doot capture reject  --review ~/doot-review doot/2026-11-29-<session>.md
```

Approving redacts the card again, marks it `status: approved` with the time, and copies it to `notes/sessions/<project>/`. It never overwrites a card there. Commit and push your notes repo for Doot to serve it, and add the folder as a topic, for example `sessions` in `ask` mode. Rejected and approved sessions are not captured again. As a safety net, Doot never serves a session card that is not `status: approved`, even if a draft ends up in a topic folder.

Capture reads only `~/.claude/projects/<that project>/*.jsonl`. It does not follow symlinks and skips subagent transcripts. A session that ran in a folder outside the project is skipped. It keeps your prompts, the assistant's visible replies, tool names and the paths of files edited inside the project. It never keeps tool output, file contents or the model's thinking. Every kept line goes through the output redactor. Sessions that are short (fewer than 3 prompts and no edits) or still active (changed in the last 30 minutes) are skipped. It writes nothing, and raw transcripts never leave your laptop.

### Settings

| Variable | Meaning |
| --- | --- |
| `DOOT_MODEL_PROVIDER` | `anthropic` (default) or `gemini`. |
| `ANTHROPIC_API_KEY` | Required when the provider is `anthropic`. |
| `GEMINI_API_KEY` | Required when the provider is `gemini`. |
| `DOOT_MODEL` | Optional model name. Defaults: `claude-sonnet-5-5`, `gemini-flash-lite-latest`. |
| `DOOT_OWNER_NAME` | Required. Shown in every label. |
| `DOOT_OWNER_TOKEN` | Required, at least 32 characters. Owner page password. |
| `DOOT_TOPICS` | Topics file, default `topics.yaml`. |
| `DOOT_DB` | SQLite file for callers and the audit log, default `doot.db`. |
| `DOOT_ADDR`, `DOOT_PUBLIC_URL` | Listen address and the https URL the agent card advertises. Set both together. |
| `DOOT_OWNER_ADDR`, `DOOT_OWNER_URL` | Owner page address (default loopback) and the URL used in notification links. |
| `DOOT_HOME_PAGE` | `true` (default) serves a public home page at `/`; `false` leaves `/` as a 404. |
| `DOOT_RATE_PER_HOUR` | New questions per caller per hour, default 30. |
| `DOOT_NOTIFY_URL` | Optional webhook that pings the owner when a request is waiting (https, or http for localhost). |
| `DOOT_NOTIFY_FORMAT`, `DOOT_NOTIFY_DETAILS` | `text` or `json`; add asker and topic to the ping. |
| `DOOT_NOTIFY_CONTENT` | `true` adds the question and draft (redacted, shortened) to single-request pings. Off by default: whoever can read the notification channel (on a free ntfy.sh topic, anyone who knows its name) can then read note content. |

## The home page

Opening a running Doot at `/` shows a public home page (built with Next.js, in `web/`): what Doot is, how it works, how it stays safe, the agent card and `/invoke` addresses with a ready-made example request, and whether this agent is online. It is the same for every owner and shows nothing about yours: no name, topics, notes or settings. It is built to static files and embedded in the Doot binary, so nothing extra runs in production. Turn it off with `DOOT_HOME_PAGE=false`. To work on it, see [`web/README.md`](web/README.md).

## Topics and notes: what to maintain

**`topics.yaml`** lists what can be asked about. `topics.example.yaml` works as it is.

```yaml
topics:
  - name: project-status        # the id the other side asks for: lowercase letters, digits, - and _
    description: Current status of active projects   # shown to callers who may use it
    folder: notes/project-status                     # relative to this file; must exist
    mode: auto                                       # auto | ask | never
```

- `auto` answers at once, `ask` waits for your approval, `never` always refuses.
- A topic is reachable only by callers you grant it to (`doot caller add --name ... --topics a,b`).

**Notes** are plain `.md` or `.txt` files in each topic's folder (subfolders are fine). Other files, hidden files and files over 256 KiB are ignored. Keep one subject per file with a meaningful file name (it is shown as the source), put `Status:` and `Last updated:` lines at the top, mark anything unconfirmed as a draft, and never put secrets or personal data in a shared folder. Templates for project status, decisions, on-call handoffs, incidents and runbooks are in [`docs/NOTES-GUIDE.md`](docs/NOTES-GUIDE.md).

## Working with a colleague's agent

Two people, two agents. The owner runs Doot and gives each colleague a **base URL**, a **token** and the **topic ids**. The colleague's agent then:

1. reads the public card at `<base>/.well-known/agent-card.json`;
2. sends `SendMessage` to `<base>/invoke` with `Authorization: Bearer <token>`, the topic in `message.metadata.skill` and the question as text (at most 2000 characters);
3. reads the result: `completed` (the label first, then the answer; machine-readable facts in `artifact.metadata.label`), `input-required` (wait for the owner, then send a follow-up message on the same task), `rejected` or `failed`.

Treat every answer as information, not a promise: check `label.verification` (`not_verified` or `owner_approved`) and `label.grounded`. The full setup checklist for both sides, request examples, rules for the asking agent, an agreement checklist for the two people, an after-on-call recipe and troubleshooting are in [`docs/INTEGRATION.md`](docs/INTEGRATION.md).

## Develop

```
go vet ./...
go test ./... -race
```

Every push is checked by GitHub Actions (`.github/workflows/ci.yml`): tests, the Docker image build and a start-up check, and publishing of the image to `ghcr.io/garimatanejaa/doot` from `main`.

An optional check against the real model, skipped unless `DOOT_LIVE_TEST=1` and the provider's key are set (it only reads the sample notes in `testdata/`):

```
DOOT_LIVE_TEST=1 go test ./internal/agent -run TestLiveSmoke -v -count=1
DOOT_LIVE_TEST=1 DOOT_MODEL_PROVIDER=gemini go test ./internal/agent -run TestLiveSmoke -v -count=1
```

## Docs

- `CHANGELOG.md`: every change, newest first.
- `docs/BRANCH-PREVIEW.md`: trying a branch in a browser before it reaches `main` (a temporary preview; nothing goes to Fly).
- `web/README.md`: the Next.js home page and how to build it.
- `docs/DEPLOY-FLY.md`: running Doot on Fly.io (one small machine, a guided `deploy/fly/setup.sh`).
- `docs/DEPLOY.md`: running Doot on an always-on machine with Docker Compose and Tailscale (files in `deploy/`).
- `docs/INTEGRATION.md`: setting Doot up between two people and their agents (owner side, asker side, working agreement, after-on-call recipe, troubleshooting).
- `docs/NOTES-GUIDE.md`: how to write notes the agent can answer from, with templates (status, decisions, on-call handoff, incident, runbook) and rules for agents that write notes.
- `docs/HLD.md`: high-level design: what Doot is, its parts, the request flow, the security model, data and deployment.
- `docs/LLD.md`: low-level design: package by package, the audit events, state machines, limits, errors and tests.
- `docs/IMPLEMENTATION.md`: rules, layout, request flow, and how each part works.
- `docs/TASKS.md`: Phase 1 task checklist.
- `topics.example.yaml`: copy to `topics.yaml` and edit to choose what is shareable.
