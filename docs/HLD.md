# Doot: high-level design

This describes what Doot is, how its parts fit together, and why it is built the way it is. For the code-level detail see `LLD.md`. The rules the code must keep are in `IMPLEMENTATION.md`.

## 1. Purpose

Doot lets one person's AI agent ask a colleague's AI agent a question instead of interrupting the colleague. The colleague (the **owner**) runs one Doot service. It answers from a notes folder the owner chose to share, over the [A2A protocol](https://a2a-protocol.org), and the owner decides, per topic, whether answers go out automatically, wait for approval, or are never given.

Phase 1 covers one scenario only: **Ask**. One owner, a handful of named colleagues ("callers"), read-only notes.

### Goals

- Answer questions from shared notes, with the source files and their dates attached.
- Give the owner control: per-topic modes, per-caller topics, approval before anything sensitive goes out, instant revocation.
- Be safe by default: unknown means no, and a mistake in the model must not widen access.
- Leave a complete, tamper-resistant record of every request and reply.

### Non-goals (Phase 1)

Multi-user accounts, company login, handoff briefs, any write access to notes, any tool beyond reading the shared folder, multiple replicas or high availability.

## 2. System context

```mermaid
flowchart LR
    Asker["Asker's agent<br/>(colleague)"] -- "A2A JSON-RPC over HTTPS<br/>bearer token" --> Public
    subgraph Doot["Doot service (one instance)"]
        Public["Public listener<br/>agent card + /invoke"]
        Owner["Owner listener<br/>approval page"]
        Core["Policy gate, agent loop,<br/>approval queue, audit"]
        Public --> Core
        Owner --> Core
    end
    Core -- "read-only tools" --> Notes[("Notes folder<br/>(one folder per topic)")]
    Core -- "questions + note text" --> LLM["Model provider<br/>Anthropic or Gemini"]
    Core --> DB[("SQLite<br/>callers, requests, audit")]
    Core -- "short ping, no content" --> Hook["Notification webhook<br/>(optional)"]
    OwnerUser["Owner's browser"] -- "Basic auth, loopback or TLS" --> Owner
    Hook -.-> OwnerUser
```

Two listeners, deliberately separate. The **public** one serves other people's agents. The **owner** one serves only the owner and binds to loopback by default.

## 3. Building blocks

| Block | Package | Responsibility |
| --- | --- | --- |
| Entry point and wiring | `cmd/doot` | Start-up checks, two listeners, graceful shutdown, `caller` and `audit` commands |
| Configuration | `internal/config` | `topics.yaml` and environment variables; fails fast; keeps secrets out of printed output |
| Notes access | `internal/notes` | The only way to read notes: a path-guarded reader, exposed as a read-only MCP server |
| Answering | `internal/agent` | Drives a model through a tool loop over the notes server; provider-neutral safety logic; Anthropic and Gemini backends |
| Policy | `internal/policy` | Decides auto / ask / never for a caller and topic; lists a caller's allowed topics |
| A2A server | `internal/a2aserver` | Agent card, bearer-token auth, limits, the request executor, labeling, task store |
| Approval | `internal/approval` | The owner's queue, the review page, the webhook notifier |
| Persistence | `internal/store` | SQLite: callers, requests, append-only audit log, export |
| Chat app (asking side) | `chat/` (Next.js, Vercel AI SDK) | A person asks colleagues' Doots from a browser. A separate program with its own hosting; it reaches a Doot only over A2A, like any other caller |
| Home page | `web/` (Next.js source), `internal/web` | A generic public page at `/`, built to static files and embedded in the binary; no Node at runtime |

Packages import downward only; nothing imports `cmd/doot`. `a2aserver` and `approval` never import each other: `cmd/doot` joins them with a small adapter.

## 4. How a question is handled

```mermaid
sequenceDiagram
    autonumber
    participant A as Asker's agent
    participant S as A2A server
    participant P as Policy gate
    participant G as Agent loop
    participant M as Model
    participant N as Notes reader
    participant Q as Approval queue
    participant O as Owner

    A->>S: SendMessage (skill = topic, text = question), bearer token
    S->>S: authenticate, size limit, rate limit, question length
    S->>S: record request (audit: received)
    S->>P: Decide(caller, topic)
    P-->>S: auto | ask | never
    alt never (or anything unknown)
        S-->>A: task rejected (same text for every reason)
    else auto or ask
        S->>G: Answer(topic, question)
        loop up to 8 turns
            G->>M: conversation + tool results
            M-->>G: tool calls (list_notes / read_note)
            G->>N: read, pinned to this topic's folder
            N-->>G: note text (data only)
        end
        G-->>S: text + sources actually read
        alt auto
            S->>S: record delivery, add label
            S-->>A: task completed (label + answer)
        else ask
            S->>Q: park the draft
            S-->>A: task input-required (no draft shown)
            Q-->>O: webhook ping (link only)
            O->>Q: approve, edit, or reject (owner page)
            A->>S: follow-up message on the same task
            S->>Q: what was decided?
            S-->>A: completed (labeled, "reviewed and approved") or rejected
        end
    end
```

Key properties of this flow:

- **Nothing blocks on the owner.** In `ask` mode the asker gets an immediate `input-required` task and collects the result later by sending a follow-up message with the same task id. The text of the follow-up is ignored; only the owner's recorded decision counts.
- **Default deny.** An unknown or revoked caller, an unlisted topic, a topic that caller was not granted, a policy error, or a missing skill all lead to the same rejection, so a caller cannot discover which topics exist.
- **Write before acting.** A request is recorded before the model is called; a reply is recorded before it is delivered; the owner's decision is recorded before it takes effect. If a record cannot be written, nothing unrecorded is sent.

## 5. Security model

Trust boundaries: the asker is semi-trusted (named, but their text is data); the model is untrusted (it can be talked into anything); notes are untrusted text; the owner is trusted.

| Concern | Mechanism |
| --- | --- |
| Unknown or revoked caller | 256-bit random tokens, stored only as SHA-256 hashes, compared in constant time over all callers; revocation is read on every decision |
| Model reaches beyond its topic | The agent builds a notes reader containing only the chosen topic. The model is never shown a topic argument; the server fills it in. A model-supplied other topic is refused |
| Path traversal, symlink escape | The reader rejects `..`, absolute paths, null bytes, hidden files, non-`.md`/`.txt` files; it resolves symlinks and re-checks the resolved target; it opens through `os.Root` |
| Prompt injection from a note or question | Text is passed as data with a system prompt that says so, but safety does not rely on the prompt: access is limited in code (above), sources come from reads that actually happened, and only two read-only tools exist |
| Ungrounded answers | If the model read no note, its text is dropped and a fixed "could not find" message is returned |
| Spoofed "approved by the owner" labels | The label is built in code from server facts, placed in its own artifact part and in structured metadata. Look-alike markers and "verified/approved by <owner>" claims in answer text are removed |
| Commitments | The prompt says dates, budgets and approvals are drafts; every label says the answer is not a commitment; sensitive topics can be `ask` mode so the owner reviews first |
| Topic probing | All refusals share one text and one shape |
| Secrets in code or logs | API keys, owner token and webhook URL come from the environment, are redacted when printed, and never logged; caller tokens are shown once at creation |
| XSS and CSRF on the owner page | `html/template` escaping, strict CSP and headers, per-request CSRF tokens, Basic auth on every route, separate listener |
| The public home page | Static files only (the page and its own build assets), identical for every owner, with no owner data. Served by a handler that allows only `GET` and `HEAD`, no directory listings, no paths outside the build, and a strict Content-Security-Policy (`default-src 'none'`, `connect-src 'self'`). It makes no requests to other sites. It can be turned off (`DOOT_HOME_PAGE=false`) |
| Flooding | Body size cap, question length cap, per-caller hourly limit, per-caller task cap, timeouts, bounded queue, digested notifications |
| Tampered history | `audit` rows cannot be updated or deleted: database triggers refuse it, and the store has no method that tries |

What Doot does not protect against: a compromised owner machine, a leaked owner token, or what the model provider does with text it receives (see the privacy note in section 9).

## 6. Data

| Data | Where | Lifetime |
| --- | --- | --- |
| Callers, their topics, token hashes | SQLite `callers`, `caller_topics` | Until you delete the file; revoke keeps the row |
| Requests (question, draft, final reply, verdict, mode, state) | SQLite `requests` | Kept |
| Audit trail (one row per step) | SQLite `audit`, append-only | Kept |
| A2A tasks | In memory, bounded store | 24 h idle, 100 per caller; lost on restart |
| Approval queue | In memory | Same as tasks; lost on restart |
| Rate-limit counters | In memory | Sliding one-hour window |
| Notes | A folder per topic, read-only | Owner-managed |
| Topics and modes | `topics.yaml` | Owner-managed |

The SQLite file is created `0600`. It holds questions and replies in plain text, so protect and back it up like the notes themselves.

## 7. Deployment view

Doot runs as a single process (one container) with:

- a public HTTP listener behind a TLS-terminating proxy or platform (the agent card must advertise an `https://` URL),
- an owner listener that stays on loopback or private networking and is reached by tunnel (or put behind TLS and the Basic-auth login),
- a persistent volume for the SQLite file, and the notes folder mounted read-only,
- secrets (model key, owner token, webhook URL) injected by the platform.

Run exactly one instance: tasks, the approval queue and rate limits are in memory, and SQLite is a single file. Do not scale to zero. The deployment files and steps are in `docs/DEPLOY.md` (Docker Compose with a read-only notes sync and Tailscale for https) and `docs/DEPLOY-FLY.md` (a single Fly.io machine). Both are written and their images are tested in CI, but neither has run on a real host yet.

## 8. Configuration at a glance

| Setting | Purpose |
| --- | --- |
| `topics.yaml` | Topics, their folders and modes (`auto`, `ask`, `never`) |
| `DOOT_OWNER_NAME`, `DOOT_OWNER_TOKEN` | Name shown in labels; password for the owner page (32+ characters) |
| `DOOT_MODEL_PROVIDER`, `ANTHROPIC_API_KEY` / `GEMINI_API_KEY`, `DOOT_MODEL` | Which model answers |
| `DOOT_ADDR`, `DOOT_PUBLIC_URL`, `DOOT_OWNER_ADDR`, `DOOT_OWNER_URL` | Where it listens and what URLs it advertises |
| `DOOT_DB`, `DOOT_TOPICS` | File locations |
| `DOOT_RATE_PER_HOUR` | New questions per caller per hour (default 30) |
| `DOOT_NOTIFY_URL`, `DOOT_NOTIFY_FORMAT`, `DOOT_NOTIFY_DETAILS`, `DOOT_NOTIFY_CONTENT` | Optional owner pings |

Start-up fails with a clear message if a required value is missing or invalid, before anything is served.

## 9. Limits and known gaps

| Limit | Value |
| --- | --- |
| Request body | 1 MiB |
| Question | 2000 characters |
| Note size read | 256 KiB |
| Model turns per answer / total time | 8 / 90 s (must stay 5 s under the 2 min write timeout; checked at start-up) |
| New questions per caller | 30 per hour (configurable) |
| Tasks per caller / idle lifetime | 100 / 24 h |
| Pending approvals | 100 in all, 20 open per caller. A decided request makes room once the asker has seen the answer |
| Owner's edited answer | 8000 characters |

Known gaps and trade-offs:

- Tasks and the approval queue are in memory. A restart drops waiting approvals; the audit trail still shows those requests as waiting.
- Requests rejected before the executor (bad token, too large, rate limited) are logged without content but are not in the audit trail.
- No pruning of old audit rows yet.
- The owner page is plain HTTP with Basic auth: loopback or TLS only.
- **Model provider privacy:** every question and every note the model reads is sent to the provider. On Google's free Gemini tier that content may be used to improve Google products and reviewed by people; use it only with sample notes. Use a paid key or Anthropic for real notes.
- The redactor (task 8b) knows common key and token formats, private key blocks, JWTs, card numbers, passwords in addresses (`postgres://user:password@host`) and settings such as `password: ...` or `API_KEY=...`. Notes pass it before the model reads them, so the model cannot be asked to spell a key out in a way the output check would miss. A secret written in another way (a password in the middle of a sentence, a key split over two lines) can still get through; keep secrets out of shared folders.
- The raw draft (before redaction) is kept in the owner's local request row and shown on the owner page so the owner can review it; only the redacted text is delivered and stored as the final text.
- Planned, not built: session cards from the owner's local sessions (tasks 15 to 17).
- The live model path has been exercised only against Gemini with the sample notes. No real colleague trial yet (task 13).

## 10. Key decisions

| Decision | Reason |
| --- | --- |
| `ask` returns `input-required` at once and the asker polls with a follow-up | A blocking call would hold a connection for hours and break under write timeouts |
| The model never sees or supplies the topic | A model cannot know the name, and letting it choose adds attack surface for no benefit |
| Sources come from recorded reads, not from model text | The model's own claims about what it used cannot be trusted |
| One provider-neutral loop with thin model backends | Safety logic stays in one place and is tested once; adding a provider cannot weaken it |
| Separate owner listener | The owner's controls never share an address, auth scheme or exposure with callers |
| Audit written before acting, enforced by database triggers | An unrecorded answer is worse than a failed one |
| The chat app is a separate TypeScript program, not part of the server | The server stays small and keeps every safety check. The AI SDK is used where it helps most: streaming, tool calls and asking the person before a question is sent |
| In the chat app and with the agent tools, reading any reply means later questions need your yes | A reply is untrusted text that could steer the asker's model. The rule is in code, so no wording can switch it off |
| Asking from the terminal is a pane inside cmux, not a terminal app of our own | People keep the terminal and agent they already use. cmux has alerts, a Dock and a browser that scripts can drive |
| The pane holds a key that can only list requests | An agent on the same computer may be able to read the pane's settings, and must not be able to approve its own question |
| Only the standard library plus listed SDKs | Fewer dependencies to trust; extra modules (YAML, SQLite driver, Gemini SDK) are explained in `IMPLEMENTATION.md` |
