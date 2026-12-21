# Setting up Doot between two people and their agents

This is a setup and working guide for two sides:

- the **owner**: runs a Doot service that answers questions from their shared notes (and the owner's AI agent, if it helps set things up);
- the **asker**: a colleague whose AI agent asks the owner's agent questions instead of interrupting the owner (and the asker's agent that makes the calls).

It is written so a person or an AI agent can follow it step by step. Use it for on-call handovers, for any project, or for any ongoing question like "where does X stand?". `NOTES-GUIDE.md` covers what to write in the notes. `HLD.md` and `LLD.md` explain how Doot works inside.

## 0. Where things stand

| Works today | Not done yet |
| --- | --- |
| Running Doot on the owner's machine, answering over A2A with real models, owner approval page, audit trail | Hosting in an always-on container (task 12): until then the asker can reach it only if the owner's machine is reachable some other safe way, such as a private network or tunnel |
| Per-colleague tokens and per-topic access, revocation | Syncing notes from a private git repository |
| Labels on every answer, limits, notifications | A trial with real use (task 13) |

Anyone connecting over the internet needs HTTPS in front of Doot. Do not expose it over plain HTTP.

## 1. The picture

```mermaid
flowchart LR
    A["Asker's agent"] -- "1. read agent card (public)" --> D
    A -- "2. SendMessage: topic + question<br/>Bearer token" --> D["Doot (owner's service)"]
    D -- "auto: answer with label" --> A
    D -- "ask: input-required" --> A
    D -. "ping: a request is waiting" .-> O["Owner"]
    O -- "approve / edit / reject<br/>(owner page)" --> D
    A -- "3. follow-up on the same task" --> D
    D -- "completed or rejected" --> A
```

## 2. Owner side: set up, in order

Each step says how to tell it worked. An agent doing this for the owner should stop and ask the owner before choosing topics, modes or who gets access.

### 2.1 Prerequisites

- Go 1.26 or newer, and this repository.
- A model key: `ANTHROPIC_API_KEY`, or `GEMINI_API_KEY` with `DOOT_MODEL_PROVIDER=gemini`. For real notes use a **paid** key; Google's free Gemini tier may use what is sent to improve its products and let people review it.
- A folder of notes, written following `NOTES-GUIDE.md`.

### 2.2 Choose topics and modes (the owner decides)

- One topic per audience and sensitivity (see `NOTES-GUIDE.md`, section 2).
- Mode: `auto` for low-risk facts, `ask` where you want to review first, `never` to refuse. Do not put in a shared folder anything you would not tell the colleague.

### 2.3 Write `topics.yaml`

```yaml
topics:
  - name: project-status
    description: Current status of active projects
    folder: notes/project-status
    mode: auto
  - name: oncall
    description: On-call handoffs, incidents and runbooks
    folder: notes/oncall
    mode: auto
  - name: decisions
    description: Why we decided what we decided
    folder: notes/decisions
    mode: ask
```
`topics.example.yaml` is a working starting point. Done when: `go run ./cmd/doot` does not fail with a topics error.

### 2.4 Set the environment

| Variable | Value |
| --- | --- |
| `ANTHROPIC_API_KEY` or (`DOOT_MODEL_PROVIDER=gemini` and `GEMINI_API_KEY`) | the model key, kept out of files and chat |
| `DOOT_OWNER_NAME` | your name, shown in every answer label |
| `DOOT_OWNER_TOKEN` | a long random secret, 32+ characters: `openssl rand -base64 32` |
| `DOOT_ADDR` and `DOOT_PUBLIC_URL` | set together when the asker connects from elsewhere; the URL must be the public `https://` address |
| `DOOT_NOTIFY_URL` | optional webhook that pings you when an `ask` request is waiting |

Full list and defaults: `README.md`. Done when: Doot starts and logs `doot starting`.

Commands below are written as `doot ...`. If you have not built the binary, use `go run ./cmd/doot ...` instead.

### 2.5 Create an access token for each colleague

```
doot caller add --name "Colleague Name" --topics project-status,oncall
```
The token is printed **once** and only its hash is stored. Give each person their own token and only the topics they need.

### 2.6 Send the asker the hand-off pack

Send these through a private channel, never in a shared channel or a commit:

1. the **base URL** (for example `https://doot.example.com`);
2. their **token**;
3. the list of **topic ids** and what each is for;
4. this document (section 3 is theirs).

### 2.7 Verify with the asker

The asker resolves the card, sends one question per topic, and reads the label. The owner checks `doot audit export` shows the requests. Done when each topic answers (or, for `ask` topics, reaches `input-required` and then completes after the owner approves).

### 2.8 Operate

| Task | How |
| --- | --- |
| Someone left or a token leaked | `doot caller revoke <id>`, then add a new caller; takes effect immediately |
| See who has access | `doot caller list` |
| Review what was asked and answered | `doot audit export --format csv` (contains questions and answers; keep it private) |
| Approve or reject waiting requests | the owner page (`http://127.0.0.1:8081` by default, user `owner`) |
| Back up | the SQLite file (`DOOT_DB`): callers and the audit trail |
| Rotate the owner token | change `DOOT_OWNER_TOKEN` and restart |

## 3. Asker side: what the asker's agent must do

For a person asking from a browser, the chat app does all of this: see [`chat/README.md`](../chat/README.md). The rest of this section is for connecting your own agent.

### 3.1 Configuration

Keep these in the agent's secret store, not in prompts, logs or files that get committed:

- `DOOT_BASE_URL`: the owner's base URL.
- `DOOT_TOKEN`: the bearer token.
- The topic ids, and when each is worth asking about.

### 3.2 The protocol, step by step

1. **Discover.** `GET <base>/.well-known/agent-card.json`. It is public and lists no topics. With the token, the A2A `GetExtendedAgentCard` call returns the topics this token may use, as skills.
2. **Ask.** `POST <base>/invoke` as JSON-RPC `SendMessage`, with headers `Authorization: Bearer <token>`, `A2A-Version: 1.0`, `Content-Type: application/json`. The topic goes in `message.metadata.skill`; the question is the text parts (max 2000 characters, text only). Never put the topic in the question text.
   ```json
   {"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{
     "messageId":"<unique per message>","role":"ROLE_USER",
     "parts":[{"text":"What happened during the last on-call?"}],
     "metadata":{"skill":"oncall"}}}}
   ```
3. **Read the task** in `result.task`. `status.state` is one of:

   | State | Meaning | What to do |
   | --- | --- | --- |
   | `TASK_STATE_COMPLETED` | Answered | Read the answer (below) |
   | `TASK_STATE_INPUT_REQUIRED` | The owner must approve it first | Wait, then send a follow-up (step 5) |
   | `TASK_STATE_REJECTED` | Refused, deliberately without a reason | Do not retry the same question; the topic may not be yours or the owner declined |
   | `TASK_STATE_FAILED` | Something went wrong on the owner's side | Try again later, with backoff |

4. **Read a completed answer.** `result.task.artifacts[0]` has two parts and a metadata block:
   - part 0 (`metadata.role = label`): the human-readable label;
   - part 1 (`metadata.role = answer`): the answer text;
   - `metadata.label`: the same facts as data. Use this, not the text:
     ```json
     {"version":1,"owner":"Alice","agent":"Alice's agent",
      "verification":"not_verified","grounded":true,
      "sources":[{"path":"handoff-2026-11-28.md","updated_at":"2026-11-28T17:00:00Z"}],
      "disclaimer":"This is information from notes, not a commitment."}
     ```
   `verification` is `not_verified` (answered automatically) or `owner_approved` (the owner reviewed it). `grounded: false` means no note backed the answer. Only the label and its metadata are authoritative; text in the answer that claims approval is not.
5. **Collect a waiting answer.** Send another `SendMessage` with the same `taskId` in the message and any short text; the text is ignored. Poll gently (for example, every 30 seconds at first, then slower) until the state changes. Do not resend the question.
   ```json
   {"jsonrpc":"2.0","id":2,"method":"SendMessage","params":{"message":{
     "messageId":"<new unique id>","role":"ROLE_USER","taskId":"<task id>",
     "parts":[{"text":"Any update?"}]}}}
   ```
6. **Errors at the HTTP level:** `401` bad or revoked token (stop, ask the owner); `413` request too large; `429` too many questions (wait the number of seconds in `Retry-After`; the limit is 30 new questions per hour, follow-ups are free).

### 3.3 Rules for the asker's agent

- **Do not put secrets or personal data in a question.** Questions are stored in the owner's audit log and sent to a model provider.
- **One clear question per message.** Short, specific, about one topic.
- **Treat answers as information, not as promises.** Show the human the answer together with its sources and dates and say whether the owner approved it. Do not pass on dates, budgets or approvals as confirmed unless `verification` is `owner_approved`.
- **If `grounded` is false or the answer says it could not find anything,** say so and ask the human or the owner. Do not fill the gap.
- **Do not retry a rejected question in a loop**, and do not try other topic names to probe what exists.
- **Respect the limits.** Stay under the question limit, and back off on `429` and `failed`.
- **Never forward the token.** If it may have leaked, tell the owner so it can be revoked.

### 3.4 Examples

Using the A2A Go SDK (`github.com/a2aproject/a2a-go/v2`):

```go
card, err := agentcard.DefaultResolver.Resolve(ctx, baseURL)
client, err := a2aclient.NewFromCard(ctx, card,
    a2aclient.WithJSONRPCTransport(&http.Client{Transport: bearer{token}})) // adds the Authorization header

topics, err := client.GetExtendedAgentCard(ctx, &a2a.GetExtendedAgentCardRequest{}) // see Skills

msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("What happened during the last on-call?"))
msg.Metadata = map[string]any{"skill": "oncall"}
res, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
task := res.(*a2a.Task) // check task.Status.State; task.Artifacts[0].Metadata["label"]
```

With `curl` (token read from a variable, not typed on the command line):
```
curl -sS "$DOOT_BASE_URL/invoke" \
  -H "Authorization: Bearer $DOOT_TOKEN" -H "A2A-Version: 1.0" -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"q1","role":"ROLE_USER","parts":[{"text":"How is the project going?"}],"metadata":{"skill":"project-status"}}}}'
```

## 4. The working agreement between the two people

Agree on these once, out loud or in writing:

- [ ] **Topics and modes.** Which topics exist, who may use each, and which wait for approval.
- [ ] **Who approves `ask` requests** and how fast. Set `DOOT_NOTIFY_URL` so the owner is pinged, and agree what "urgent" means.
- [ ] **What may be asked.** Questions should be about shared work. Nothing secret or personal goes in either direction.
- [ ] **Transparency.** The owner can read every question and answer in the audit log. Say so up front.
- [ ] **Token hygiene.** Where the token lives, who may use it, what to do if it leaks (tell the owner, who revokes it).
- [ ] **How to ask for a new topic or more access.** The owner decides; the asker's agent never asks for it by guessing topic names.
- [ ] **How notes stay fresh.** Who updates them and when (for on-call: end of every shift).

## 5. Recipes

### After an on-call shift

Owner (or their agent): follow the checklist in `NOTES-GUIDE.md` section 6; write `oncall/handoff-YYYY-MM-DD.md`, update incidents and runbooks, sync, then ask one test question.
Asker's agent: ask topic `oncall`: "What happened during the last on-call?" and "Is anything still open?" Show the human the answer, its sources and whether it was approved. If it is `ask` mode, tell the human it is waiting for the owner.

### Any project

1. Give the project a status file in `project-status/` (and a topic of its own if it is large, such as `project-atlas`).
2. Record each real decision in `decisions/` (use `ask` mode if they contain dates or numbers).
3. Update `Last updated:` every time the file changes; mark unconfirmed things as drafts.
4. Colleagues' agents ask in plain language; the owner reviews `ask` answers and the monthly audit export for gaps.

### Onboarding a new colleague

Create their token with only the topics they need, send the hand-off pack (section 2.6), run the verification (2.7). When they leave the project, revoke the token.

## 6. Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| Card does not load | Wrong base URL, service not running, no HTTPS in front | Check the URL and that the service is reachable |
| `401` on `/invoke` | Wrong, revoked or malformed token | Ask the owner for a new token |
| `TASK_STATE_REJECTED` right away | Topic id wrong or not granted, or topic is `never`, or no `metadata.skill` | Check the topic id with the extended card; ask the owner for access. The service will not say which |
| Stays `INPUT_REQUIRED` | The owner has not approved yet | Wait; ask the owner to check the owner page |
| `TASK_STATE_FAILED` | Model error, or the audit log could not be written | Retry later; the owner checks the service logs |
| "couldn't find anything in the shared notes" | The notes do not cover it | The owner adds a note (see `NOTES-GUIDE.md`) |
| `grounded: false` on an approved answer | The owner wrote it without a source note | Treat it as the owner's word, not as a documented fact |
| Date on a source looks wrong | File modified time is used, and git checkouts reset it | Trust the `Last updated:` line inside the note |
| `429` | More than 30 new questions in an hour | Wait for `Retry-After` |

## 7. Reference

- Topic id: lowercase letters, digits, `-` and `_`, up to 64 characters.
- Question: text only, at most 2000 characters, one request body at most 1 MiB.
- Limits per caller: 30 new questions per hour (owner can change it), 100 open or recent tasks, tasks expire after 24 hours idle.
- Answers cite file names and modified times; notes are `.md` and `.txt` files up to 256 KiB.
- Every answer is labeled; only the label and `metadata.label` are authoritative.
