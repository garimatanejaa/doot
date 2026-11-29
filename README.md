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

## Status

Phase 1 backend, tasks 1 to 11 of 13 done (see `docs/TASKS.md`): the notes reader, topic config, A2A server and agent card, caller tokens, policy gate, labeling, owner approval page, notifications and the audit log. Still to do: deployment (12) and a trial with a real colleague (13).

The tests use fakes. The service has not yet been run against the live model or a real colleague's agent; the optional live check is described below.

## Run

```
cp topics.example.yaml topics.yaml      # choose what is shareable
export ANTHROPIC_API_KEY=...            # the model key
export DOOT_OWNER_NAME="Your Name"      # shown in every answer label
export DOOT_OWNER_TOKEN="$(openssl rand -base64 32)"   # password for the owner page
go run ./cmd/doot
```

The A2A endpoint listens on `127.0.0.1:8080` and the owner page on `127.0.0.1:8081`. The owner page uses HTTP Basic auth (user `owner`) and is never on the public listener.

### Callers and the audit log

```
go run ./cmd/doot caller add --name "Colleague" --topics project-status,decisions   # prints a token once
go run ./cmd/doot caller list
go run ./cmd/doot caller revoke <id>
go run ./cmd/doot audit export --format json     # or csv; also --since DATE, --request ID
```

### Settings

| Variable | Meaning |
| --- | --- |
| `ANTHROPIC_API_KEY` | Required. The model key. |
| `DOOT_OWNER_NAME` | Required. Shown in every label. |
| `DOOT_OWNER_TOKEN` | Required, at least 32 characters. Owner page password. |
| `DOOT_TOPICS` | Topics file, default `topics.yaml`. |
| `DOOT_DB` | SQLite file for callers and the audit log, default `doot.db`. |
| `DOOT_ADDR`, `DOOT_PUBLIC_URL` | Listen address and the https URL the agent card advertises. Set both together. |
| `DOOT_OWNER_ADDR`, `DOOT_OWNER_URL` | Owner page address (default loopback) and the URL used in notification links. |
| `DOOT_RATE_PER_HOUR` | New questions per caller per hour, default 30. |
| `DOOT_NOTIFY_URL` | Optional webhook that pings the owner when a request is waiting (https, or http for localhost). |
| `DOOT_NOTIFY_FORMAT`, `DOOT_NOTIFY_DETAILS` | `text` or `json`; add asker and topic to the ping. |

## Develop

```
go vet ./...
go test ./... -race
```

An optional check against the real model, skipped unless both variables are set:

```
DOOT_LIVE_TEST=1 go test ./internal/agent -run TestLiveSmoke -v -count=1
```

## Docs

- `docs/IMPLEMENTATION.md`: rules, layout, request flow, and how each part works.
- `docs/TASKS.md`: Phase 1 task checklist.
- `topics.example.yaml`: copy to `topics.yaml` and edit to choose what is shareable.
