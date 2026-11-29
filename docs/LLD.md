# Doot: low-level design

How the code works, package by package. Read `HLD.md` first for the picture and the reasons; this file is for someone changing the code. Names and numbers here are from the code; if they disagree, the code wins and this file needs a fix.

## 1. Layout and dependency rules

```
cmd/doot/        main.go      start-up, two listeners, shutdown
                 server.go    http.Server settings, timeout check
                 cli.go       `doot caller ...` and command dispatch
                 audit.go     `doot audit export`
                 approvals.go adapter: approval.Queue -> a2aserver.Approvals
internal/config/ config.go    topics.yaml        env.go  environment
internal/notes/  reader.go    path-guarded reader  server.go  MCP server  notes.go  types
internal/agent/  agent.go     shared loop and safety logic
                 anthropic.go gemini.go   model backends
internal/policy/ policy.go (Gate, Mode)   gate.go (CallerGate)
internal/a2aserver/ server.go auth.go limits.go ratelimit.go taskstore.go
                 executor.go label.go approvals.go
internal/approval/ queue.go page.go notifier.go
internal/store/  store.go audit.go sqlite.go token.go  migrations/*.sql
internal/web/    web.go   the embedded home page handler        dist/ (generated; only .gitkeep is tracked)
web/             Next.js project (static export)               scripts/embed.mjs copies out/ into internal/web/dist
deploy/          Dockerfile docker-compose.yml env.example topics.example.yaml backup.sh
                 notes-sync/sync.sh (+ test-sync.sh)   tailscale/serve.json
```

| Package | May import |
| --- | --- |
| `config` | nothing internal |
| `notes` | nothing internal (it takes a topic-to-folder map) |
| `store` | nothing internal |
| `web` | nothing internal |
| `policy` | `config`, `store` |
| `agent` | `notes` |
| `approval` | `store` |
| `a2aserver` | `agent`, `policy`, `store` (and an `http.Handler` for the home page, passed in by `cmd/doot`) |
| `cmd/doot` | everything |

`a2aserver` and `approval` do not import each other. `cmd/doot/approvals.go` converts between `approval.Item` and `a2aserver.Pending/Outcome`.

## 2. `internal/config`

**`config.go`**: `Topic{Name, Description, Folder, Mode}` and `Config{Topics}`.
`Load(path)` decodes YAML with `KnownFields(true)` (unknown keys are errors) and validates, collecting every problem with `errors.Join`:
- at least one topic;
- name matches `^[a-z0-9][a-z0-9_-]{0,63}$` and is unique (`ValidTopicName` exports the rule);
- mode is `auto`, `ask` or `never` (no default: a missing mode is an error);
- folder is required, relative paths resolve against the file's directory, and it must exist and be a directory.
On any error it returns `nil` and the error; the service never runs with a half-valid policy.

**`env.go`**: `Env` holds everything from the environment. `LoadEnv(getenv)` is pure (takes a lookup function) and:
- sets defaults (`topics.yaml`, `doot.db`, `127.0.0.1:8080`, owner page `127.0.0.1:8081`, 30 questions/hour, provider `anthropic`, notify format `text`);
- rejects `DOOT_ADDR` without `DOOT_PUBLIC_URL`, an owner address equal to the public one, a bad provider, model name, rate, owner name (one line, 1 to 64 characters, no control characters), notify URL (https, or http to localhost; no credentials), format or owner URL;
- derives `OwnerURL` from `OwnerAddr` only when notifications are on and the owner address is loopback.
`RequireServe()` is what the running service additionally needs: the chosen provider's key, `DOOT_OWNER_NAME`, and a `DOOT_OWNER_TOKEN` of at least 32 characters. The `caller` and `audit` commands do not call it. `ModelKey()` returns the key for the chosen provider.
`Env.String()` and `GoString()` redact the three secrets (token, webhook URL, both model keys), so printing an `Env` can never leak them. Error messages never echo secret values.

## 3. `internal/notes`

**`reader.go`**: `Reader` has `List(ctx, topic)` and `Read(ctx, topic, path)`. `NewFSReader(map[topic]folder)` is the implementation. An unknown topic is `ErrDenied`.

`cleanRel(path)` is purely lexical, so its verdict cannot depend on what exists outside the folder:
1. reject empty, null byte, backslash, leading `/`, absolute paths;
2. split on `/`, skip empty and `.` segments, reject `..` and any segment starting with `.` (hidden);
3. reject if nothing is left, or the extension is not `.md` or `.txt` (case-insensitive).

`resolve(root, rel)` then evaluates symlinks on the real path:
1. `filepath.EvalSymlinks`; if the file is missing, `missingOrDenied` walks up to the nearest existing ancestor and returns `ErrDenied` if it resolves outside the root, else `ErrNotFound`, so outside paths look the same whether or not they exist;
2. the resolved path must be strictly inside the resolved root (separator-aware, so `notes-evil` is not inside `notes`);
3. the resolved target is run through `cleanRel` again, so a visible symlink cannot expose a hidden or non-note file.

`Read` opens the resolved relative path through `os.OpenRoot(root)`, so even a swap after the check cannot leave the folder; requires a regular file; rejects `> MaxReadBytes` (256 KiB) with `ErrTooLarge` and never truncates. Errors are fixed sentinels and never contain a path. `Note.Path` is the path as requested; `UpdatedAt` is the file's mtime.

`List` walks the folder: skips hidden directories and files, lists only allowed extensions, lists a symlink only if `resolve` accepts it and it points at a regular file, never follows directory symlinks, returns sorted slash-separated paths.

**`server.go`**: `NewServer(Reader)` returns an MCP server with exactly two tools, both marked `ReadOnlyHint`:
- `list_notes{topic}` -> `{topic, paths[]}`
- `read_note{topic, path}` -> `{path, body, updated_at}` (RFC 3339 UTC)
Errors from the reader become tool errors with the sentinel text.

## 4. `internal/agent`

**Types**: `Answer{Text, Sources[]Source{Path, UpdatedAt}}`; `Answerer` is the interface `a2aserver` uses. `NotFoundText` is the fixed no-answer message.

**`Options`**: `Provider`, `Topics map[topic]folder`, `APIKey`, `BaseURL` (tests), `Model`, `MaxTurns` (8), `MaxTokens` (1024 Anthropic, 4096 Gemini), `MaxRetries`, `Timeout` (`DefaultTimeout` 90 s). `New` fails closed on no key, no topics, or an unknown provider.

**Provider seam** (`agent.go`): a `backend` starts a `conversation`; `conversation.next(ctx, results)` sends tool results and returns a `turn{Text, Calls}`. Provider-neutral types: `toolDef`, `toolCall`, `toolResult`. Everything that matters for safety is in `Answer`, not in a backend.

**`Answer(ctx, topic, question)`**:
1. cancelled context or unknown topic -> error, no model call;
2. wrap `ctx` with the total timeout;
3. build a **recorder** around `notes.NewFSReader({topic: folder})` (a reader that knows only this topic) that remembers every successful read (path and mtime);
4. start an in-process MCP server and client over that reader (`mcp.NewInMemoryTransports`);
5. `toolDefs` lists the tools and **removes `topic` from every schema** (properties and required), so the model sees only `path`;
6. start the conversation with the question wrapped in `<question>` tags (with `<` escaped) and the system prompt;
7. loop up to `MaxTurns`: `next`; if the turn has tool calls, run each through `runTool` and loop; otherwise finish;
8. `runTool`: refuse names not in the notes tool set (`unknown tool`); parse the arguments (`invalid tool input` if not a JSON object); if the model supplied a `topic` that is not the pinned one, refuse (`that topic is not available`); set `args["topic"]` to the pinned topic; call the MCP tool; return its text and error flag;
9. finish: `sources = recorder.sources()` (deduplicated, sorted by path). **No sources -> `Answer{Text: NotFoundText}`**, discarding the model's text. Otherwise the answer is the model's text and the real sources;
10. exceeding the turn limit is an error.

**Errors**: a backend returns `*modelError{status, reason}` and nothing else from the provider. `sanitize` maps a cancelled/expired context to the context error, a `modelError` to `agent: model request failed (status N REASON)`, and anything else to a bare failure. `reason` survives only if it matches `^[A-Z][A-Z_]{1,39}$` (for example `RESOURCE_EXHAUSTED`). Provider message text is dropped because it can contain URLs, keys or the question.

**`anthropic.go`**: `anthropic-sdk-go`, default model `claude-sonnet-5-5`, Messages API. Tool results go back as `tool_result` blocks in a user message; the assistant message is appended with `ToParam`.

**`gemini.go`**: `google.golang.org/genai`, `BackendGeminiAPI`, **`APIVersion: "v1beta"`** (the SDK's default `v1` returns 404 for `-latest` aliases), `RetryOptions.Attempts = MaxRetries+1`, default model `DefaultGeminiModel = "gemini-flash-lite-latest"` (an alias, because `gemini-2.5-flash` and `-lite` are no longer offered to new accounts). Tools are `FunctionDeclarations` with `ParametersJsonSchema`. The system prompt goes in `SystemInstruction`. Tool results are `functionResponse` parts with `{"output": text}` or `{"error": text}` (id copied if present). The model's own content is appended to the history unchanged (it may carry signatures); "thought" parts are not treated as answer text; missing call ids are synthesised.

## 5. `internal/policy`

`Mode` is `auto`, `ask` or `never`. `Gate.Decide(ctx, callerID, topic) (Mode, error)` is the interface. `CallerGate` (`NewGate(callers, topics)`) implements it and also `AllowedTopics`:
- `Decide` reads the caller **fresh on every call** (`CallerByID`). Not found, revoked, a topic not configured, a topic not in the caller's `Topics`, or an unrecognised configured mode all return `never`. A store error returns `never` and the error.
- `AllowedTopics` returns the caller's topics that are also configured and not `never`, as `Skill{Topic, Description}` sorted by topic. Unknown or revoked callers get none.

## 6. `internal/a2aserver`

### 6.1 `server.go`: building the handler

`New(Options)` validates and returns an `http.Handler`:
- required: `Name`, `PublicURL` (http(s), host, no credentials/query/fragment), `Callers`, `OwnerName` (validated like the env value);
- `Gate`, `Answerer`, `Approvals` and `Audit` must be set together (the real executor); with none, the executor rejects every task; with an explicit `Executor` that one is used (tests);
- negative rate, TTL or cap are errors; zero means the defaults (`DefaultRatePerHour` 30, `DefaultTaskTTL` 24 h, `DefaultMaxTasksPerCaller` 100).

Routes (`http.ServeMux`, method-qualified):
- `GET /{$}` and `GET /_next/{path...}`: the home page handler, only when `Options.Home` is set (`cmd/doot` sets it unless `DOOT_HOME_PAGE=false`);
- `GET /.well-known/agent-card.json`: static public card, JSON-RPC interface at `<PublicURL>/invoke`, no skills, `extendedAgentCard: true` when `Skills` is set;
- `POST /invoke`: `authenticate` -> `limitBody` -> `rateLimit` -> A2A JSON-RPC handler;
- everything else: 404.

The SDK handler is created with a call interceptor, the bounded task store, and (if `Skills` is set) an extended-card producer.

### 6.2 `auth.go`

`authenticate`:
1. parse `Authorization: Bearer <token>`: scheme case-insensitive, one space, token of `[A-Za-z0-9-._~+/]` plus trailing `=`, at most 256 characters; anything else is rejected without touching the store;
2. `CallerByTokenHash(sha256 hex of token)`;
3. not found, revoked and malformed all call `deny`: status 401, `WWW-Authenticate: Bearer`, body `unauthorized`, one log line with a reason code (never the credential);
4. a store error returns 503 `service unavailable` (deny, never allow);
5. on success the caller is stored in the request context (`CallerFromContext`).

`callerInterceptor.Before` (per A2A call): requires a caller in the context (else `ErrUnauthenticated`), sets `CallContext.User = {Name: callerID, Authenticated}` which becomes `ExecutorContext.User`, enforces the question length (`checkQuestion`), and for a new `SendMessage` (no `TaskID`) asks the task store `hasRoom`.

### 6.3 `limits.go`, `ratelimit.go`

- `limitBody`: reads at most `MaxRequestBytes` (1 MiB) through `http.MaxBytesReader`, even for chunked bodies; over the limit -> 413; otherwise the buffered body replaces `r.Body`.
- `checkQuestion`: sums the runes of all text parts of a `SendMessageRequest`; over `MaxQuestionRunes` (2000) -> `ErrInvalidParams` with a message that does not repeat the text.
- `rateLimit`: peeks at the JSON-RPC `method` and `params.message.taskId`; only `SendMessage` and `SendStreamingMessage` with no task id count. Sliding one-hour window per caller id; refused requests are not recorded (so hammering cannot extend the lock); over the limit -> 429 with `Retry-After`.

### 6.4 `taskstore.go`: `boundedStore`

Implements `taskstore.Store` because the SDK's in-memory store cannot delete. Tasks are JSON-cloned on the way in and out. Per user (the authenticated caller id): another user's task is `ErrTaskNotFound`.
- Expiry: a task idle longer than the TTL is dropped (swept on every operation); activity refreshes it.
- Cap: `Create` at the cap evicts that caller's oldest **terminal** task; if none is terminal it returns an error. `hasRoom(user)` answers the same question up front, so the interceptor can refuse before any model call (the SDK applies `Create` asynchronously, so a refusal there would be too late).
- `List` returns one page (no token). Contents are lost on restart.

### 6.5 `executor.go`: the request flow

`executor` holds `gate`, `answerer`, `approvals`, `audit`, `owner`. Helpers inside `Execute`: `start` (emit the submitted task once, before any model call), `finish` (status update with a message), `rec` (one audit write, returns success), `refuse(reason)`, `fail(reason)`, `complete(...)`.

New request (no stored task):
1. identity must be authenticated, else a plain rejection;
2. `parseRequest`: topic from `message.metadata["skill"]` (string), question from the text parts joined and trimmed; never from the question text;
3. `RecordRequest` (event `received`); failure -> `fail("audit_unavailable")` with no model call;
4. unparsable -> `refuse("invalid_request")`; `Gate.Decide` error -> `refuse("policy_error")`;
5. by mode:
   - `auto`: `mode_decided` -> start -> `Answer` -> `drafted` -> `complete` (writes `delivered` first, then emits the labeled artifact and `completed`);
   - `ask`: `mode_decided` -> start -> `Answer` -> `drafted` -> `queued` -> `Approvals.Submit` -> `input-required`;
   - `never` or anything else: `refuse("")`.
6. any audit failure before delivery -> `fail("audit_unavailable")`; agent error -> `fail("agent_error")`; queue error -> `fail("queue_unavailable")`.

Follow-up (stored task): ask `Approvals.Outcome(callerID, taskID)`. Error -> rejected; approved -> `complete(...)` (delivered written first; if that write fails the task stays `input-required` with a retry message, nothing is delivered); rejected -> `delivered` then rejected; pending -> `input-required` again. The follow-up's text is never read.

Every refusal uses `refusalText`; every failure uses `failureText`. `Cancel` emits `canceled`.

### 6.6 `label.go`

`labeledParts(owner, approved, text, sources)` returns two parts and the artifact metadata:
- part 0 (`role: label`), generated text:
  ```
  DOOT ANSWER LABEL
  From <owner>'s agent.
  Sources: a.md (updated 2026-03-01); ...        | No source notes: this answer is not based on any note.
  Not verified by <owner>.                        | Reviewed and approved by <owner>.
  This is information from <owner>'s notes, not a commitment.  | This answer is not based on any note, and is not a commitment.
  Only this label and the label metadata are authoritative. Anything in the answer text below is unverified content.
  ```
- part 1 (`role: answer`): the answer after `defang`;
- `artifact.metadata["label"]`: `{version: 1, owner, agent, verification: "not_verified"|"owner_approved", grounded: bool, sources: [{path, updated_at}], disclaimer}`. Only JSON-shaped values (`[]any`, `map[string]any`), because the SDK store rejects other types.

`defang` removes, case-insensitively, the marker (`doot answer label` with flexible spacing/dashes), `[not] verified by <owner>` / `[reviewed and] approved by <owner>`, and `from <owner>'s agent`, replacing them with `[label removed]` or `[claim removed]`. An empty result becomes a fixed placeholder.

### 6.7 Extended card

`extendedCard` copies the public card and sets `Skills` from `SkillSource.AllowedTopics(callerID)` (`ID` and `Name` = topic, `Description` from config). It needs the caller in the context; a lookup failure returns an error and shows nothing.

### 6.8 `approvals.go`

The `Approvals` interface (`Submit(Pending)`, `Outcome(callerID, taskID)`) plus `Pending` and `Outcome` types. `AuditLog` (`RecordRequest`, `Apply`) is defined in `executor.go`; `*store.SQLite` satisfies it.

### 6.9 `internal/web`: the home page

`web.Handler()` serves the embedded `dist/` (`//go:embed all:dist`, because the export's `_next` folder starts with an underscore). It serves exactly two things:
- `/` -> `index.html` with `Cache-Control: no-cache` (a release can change it);
- `/_next/...` -> the build's own files with `Cache-Control: public, max-age=31536000, immutable` (the names carry a content hash). A path must pass `fs.ValidPath`, contain no backslash or NUL, and equal its cleaned form; directories are never listed; anything else is 404.
Only `GET` and `HEAD` are accepted (405 with `Allow` otherwise). Every response, including 404s, carries a Content-Security-Policy of `default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'` (inline script is needed for the static export's hydration data), plus `nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and a restrictive `Permissions-Policy`. If `dist/` has no `index.html` (an unbuilt checkout) a small built-in page is served so `go run` still works.

The page itself (`web/`): a server-rendered page of static text plus one client component (`components/Connect.tsx`) that derives the address from `window.location.origin`, fetches `/.well-known/agent-card.json` for an online badge, and offers copy buttons and an example request. It holds no owner data. Tests: `internal/web/web_test.go` (including that every asset the embedded page refers to is served) and the mounting tests in `internal/a2aserver/home_test.go`.

## 7. `internal/approval`

### 7.1 `queue.go`

`Item{ID (= task id), CallerID, Topic, Question, DraftText, DraftSources, State, Verdict, FinalText, CreatedAt, UpdatedAt, DecidedAt}`. ID must match `^[A-Za-z0-9_-]{1,64}$`.

`Queue` (mutex, bounded by `max`, items expire `ttl` after last activity): `Submit`, `Get`, `Pending` (oldest first), `Recent(n)` (newest decision first), `Approve(id, text)`, `Reject(id)`, `Outcome(callerID, id)` (only the asker's own item; refreshes the item's lifetime).

State machine: `pending -> approved` (verdict `approved` if the trimmed text equals the draft, else `edited`) or `pending -> rejected`. A decision is final (`ErrAlreadyDecided`). `Approve` requires 1 to 8000 characters (`MaxFinalTextRunes`).

Hooks: `SetRecorder(Recorder)`: `Approve`/`Reject` first write the decision through `Recorder.Apply` (event `approved`/`edited`/`rejected`, state `completed`/`rejected`, verdict, final text, decided-at) while holding the queue lock, and only on success change memory; failure -> `ErrAudit`. `SetNotifier(Notifier)`: after a successful `Submit`, outside the lock, `Notify(copy)`.

### 7.2 `page.go`: the owner page

`NewHandler(queue, callers, token)` requires a token of at least 32 characters. Routes: `GET /` (pending and recent), `GET /request/{id}`, `POST /request/{id}/approve`, `POST /request/{id}/reject`.
- `guard` wraps everything, including unknown paths: Basic auth with user `owner`; user and password are compared as SHA-256 digests with `subtle.ConstantTimeCompare`; failure -> 401 with `WWW-Authenticate: Basic`. It then sets CSP (`default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'`), `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Cache-Control: no-store`.
- CSRF: a hidden field `csrf` = hex HMAC-SHA256 over `"decide:"+id`, keyed by `sha256("doot-csrf:"+token)`; verified with `hmac.Equal`; missing or wrong -> 403.
- Forms are limited to 64 KiB (413 beyond); text must be valid UTF-8.
- Outcomes: success -> 303 to `/`; unknown id -> 404; already decided -> 409; audit failure -> 500 with a generic message; invalid text -> 400.
- Templates are `html/template` (auto-escaping, including inside `<textarea>`). A draft without sources shows a warning.

### 7.3 `notifier.go`

`WebhookNotifier` implements `Notifier`. `Notify` only increments a counter (remembering the first item) and signals a channel, so it never blocks. One worker goroutine:
1. waits for a signal, takes the pending count and first item;
2. builds the message: one item -> `A request is waiting for your approval. Review: <ownerURL>/request/<id>` (with `From <name> about <topic>.` when `Details` is on, both passed through `clean`); several -> `N new requests are waiting for your approval. Review: <ownerURL>/`;
3. sends up to `Attempts` (3) times with doubling backoff (2 s); retries on network errors, 429 and 5xx, not on other 4xx; redirects are not followed; 10 s per request;
4. on final failure keeps the count so the next ping covers it, logging only `notification failed`, host and status;
5. waits `MinGap` (1 minute) before the next ping.
Formats: `text` (body plus `Title` and `Click` headers) and `json` (`{"text": msg, "content": msg}`). The URL is validated (https, or http to localhost, no credentials) and never appears in logs or errors. The question and the draft are never in a ping. `clean` keeps letters, digits, space and `-_.'`, collapses spaces, and truncates to 40 characters.

## 8. `internal/store`

### 8.1 Schema (migrations `0001`, `0002`)

```sql
callers(id PK, name, token_hash UNIQUE (64 hex), created_at, revoked_at)
caller_topics(caller_id -> callers, topic, PK(caller_id, topic))
requests(id PK, caller_id -> callers, topic, question,
         state CHECK in (submitted, working, input-required, completed, rejected, failed),
         mode, draft_text, draft_sources JSON, final_text, verdict,
         created_at, updated_at, decided_at)
audit(id INTEGER PK AUTOINCREMENT, request_id, at, event, detail)   -- no FK on purpose
TRIGGER audit_no_update BEFORE UPDATE ON audit -> RAISE(ABORT)
TRIGGER audit_no_delete BEFORE DELETE ON audit -> RAISE(ABORT)
```
Migrations are embedded, applied in order, each in a transaction, tracked in `schema_migrations`; re-opening is idempotent. The file is created `0600`, foreign keys on, busy timeout 5 s, one connection.

### 8.2 Callers

`AddCaller(name, topics, tokenHash)` validates (name, at least one topic, 64 lowercase hex), deduplicates and sorts topics, generates `c_<16 hex>`. `ListCallers`, `RevokeCaller` (idempotent, keeps the first time, `ErrNotFound` for unknown), `CallerByID`, `CallerByTokenHash` (loads all callers and compares every stored hash with `subtle.ConstantTimeCompare` without exiting early; a match costs one extra topics query). `NewToken()` is 32 `crypto/rand` bytes as unpadded base64url; `HashToken` is hex SHA-256.

### 8.3 Requests and audit

- `RecordRequest(r)`: inserts the request and a `received` audit row in one transaction.
- `Apply(id, event, detail, mutate)`: one transaction that loads the request, applies `mutate`, **restores the identity fields** (id, caller, question, created-at), refuses leaving a terminal state or entering an unknown one (`ErrInvalidTransition`), writes the row, appends the audit row. An unknown event or a detail over 8 KiB is refused before anything is written. `mutate` may be nil for audit-only events.
- `GetRequest`, `Audit(requestID)`, `Export(filter)` (requests oldest first with the caller's name and full trail; `Since`, `RequestID` filters). No method updates or deletes audit rows.
- Times are stored as fixed-width UTC text so they sort correctly.

### 8.4 Audit events

| Event | Written when | State after | Detail |
| --- | --- | --- | --- |
| `received` | request accepted by the executor | submitted | empty |
| `mode_decided` | policy decided | working, or rejected for never | `{"mode":"auto\|ask\|never"}` plus `"reason":"invalid_request\|policy_error"` when refusing for that |
| `drafted` | agent returned | unchanged | `{"grounded":bool,"sources":[{path,updated_at}]}` (sets draft text and sources) |
| `queued` | draft parked for the owner | input-required | `{}` |
| `approved`, `edited`, `rejected` | owner decided (written by the queue) | completed or rejected | `{"verdict":"..."}` (sets verdict, final text, decided-at) |
| `failed` | something went wrong | failed | `{"reason":"agent_error\|audit_unavailable\|queue_unavailable"}` |
| `delivered` | reply handed to the asker | completed or rejected | `{"state":"completed\|rejected"}` (auto answers also set the final text) |

## 9. `cmd/doot`

**Start-up** (`run` -> `runWith`): `RequireServe`; open the owner listener; `config.Load`; open the store; check `agentTimeout + 5 s <= write timeout`; build the agent; build the queue (recorder = store, notifier if `DOOT_NOTIFY_URL`); build the A2A handler and the owner handler; log a warning for Gemini and, when ask topics exist without a webhook, for missing notifications; serve both with `newHTTPServer` (read-header 10 s, read 30 s, write 2 min, idle 2 min, 64 KiB headers); on cancel, shut both down (5 s). Anything invalid stops start-up before a request is served.

**Commands** (`runCLI`): `caller add --name --topics` (topic names validated; prints the token once as `token: ...`), `caller list`, `caller revoke ID` (an unknown id says only "no caller found"), `audit export [--format json|csv] [--since DATE|RFC3339] [--request ID]`, and `healthcheck` (GET the local agent card; 0 only on a 200, 3 second limit, wildcard listen addresses probed as 127.0.0.1; needs no secrets). Export prints nothing until the data is read; JSON is one request per line with nested events, CSV one row per event with cells starting `= + - @ tab CR` prefixed by `'`; a note on stderr says it contains questions and answers. No token or hash is ever included.

**Adapter** (`approvals.go`): `approvalsAdapter` turns `a2aserver.Pending` into `approval.Item` and an `approval.Item` into `a2aserver.Outcome`.

## 10. States, end to end

```mermaid
stateDiagram-v2
    [*] --> submitted: received
    submitted --> rejected: never / refused
    submitted --> failed: audit or agent error
    submitted --> working: mode_decided auto|ask
    working --> completed: auto, delivered
    working --> failed: agent / audit / queue error
    working --> input_required: ask, queued
    input_required --> completed: owner approved or edited, collected
    input_required --> rejected: owner rejected, collected
    completed --> [*]
    rejected --> [*]
    failed --> [*]
```
(`input_required` is `input-required` in the data.) The owner's decision sets the request's state at decision time; the asker sees it on the next follow-up, when `delivered` is written.

## 11. Errors and what is exposed

| Situation | Asker sees | Recorded |
| --- | --- | --- |
| Bad, missing or revoked token | 401, same body | log line with reason code |
| Too large / too many / too long | 413 / 429 + `Retry-After` / invalid-params error | log or none |
| Not allowed, unknown topic, never, policy error, bad request | rejected task, one fixed text | `mode_decided` (never) + `delivered` |
| Agent or model error | failed task, fixed text | `failed` with a reason code |
| Audit write fails before delivery | failed task, fixed text | log |
| Store down during auth | 503 | log |

Raw provider or database errors are logged server-side only where they carry no secrets, and never sent to the asker.

## 12. Concurrency

- `store.SQLite` uses one connection, so writes are serialised; `Apply` and `RecordRequest` are transactions.
- `approval.Queue` holds its mutex across the recorder write so two decisions cannot interleave; a test fires 20 concurrent decisions and exactly one wins.
- `boundedStore`, `rateLimiter` and the notifier counter each have their own mutex. The notifier has one worker goroutine.
- The cap check (`hasRoom`) and `Create` are not atomic together; `Create` is the hard bound, so a race can only waste one model call.
- Executors run in their own goroutines (SDK behaviour) and share only the types above.

## 13. Tests

Run: `go vet ./...` and `go test ./... -race`.

| Layer | How it is tested |
| --- | --- |
| notes | temp-dir fixtures with symlinks, hidden files, oversized files; MCP over in-memory transports |
| agent | fake Anthropic and fake Gemini HTTP servers driven by the same scripted turns; scenarios: grounded answer, sources from real reads, other topic, escapes, injected notes, unknown tools, no sources, turn limit, sanitised errors, deadline, API version, topic hidden from the model |
| policy, config, store | table tests; the store tests also open the database file with a raw connection to prove the triggers |
| a2aserver | in-memory audit and approvals fakes; real HTTP through `httptest` with the SDK client; auth, limits, rate limit, task store bounds, labels, modes, isolation between callers |
| approval | queue state machine, concurrency, the page (auth, CSRF, escaping, limits), the notifier against a fake webhook |
| cmd/doot | start-up failures, CLI, audit export, and end-to-end runs through `run` (token -> gate -> agent -> answer -> audit), including owner decisions through the page |
| live | `internal/agent/live_test.go`, skipped unless `DOOT_LIVE_TEST=1` and the provider's key are set; reads only the sample notes |

The default test run never touches the network.

`.github/workflows/ci.yml` runs all of the above on every push, plus `deploy/notes-sync/test-sync.sh`, validates `deploy/docker-compose.yml`, builds the image and starts it hardened (read-only, non-root, no capabilities), waits for the health check, and checks the public card and the 401 on `/invoke`. On `main` and version tags it publishes the image to GHCR.

## 14. Extending

- **New model provider:** implement `backend` and `conversation` in `internal/agent`, add a case to `New`, a constant, config validation and key handling in `config/env.go`, a fake server test mirroring `gemini_test.go`. The safety loop needs no change.
- **New audit event:** add the constant and `validEvents` entry in `store`, write it with `Apply`, and add it to the table in section 8.4.
- **Different approval queue:** implement `a2aserver.Approvals` and adapt it in `cmd/doot`; keep `Submit` non-blocking and `Outcome` scoped to the asker.
- **Persistence for tasks and approvals:** replace `boundedStore` and `approval.Queue` storage; the executor and interfaces stay the same.
