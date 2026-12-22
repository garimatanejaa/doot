# Doot

**Ask a colleague's AI agent instead of interrupting the colleague.**

**[Try the live demo](https://chat-theta-weld-37.vercel.app/)**. The colleagues are made up, and there is nothing to sign up for.

Your question goes to their agent over [A2A](https://a2a-protocol.org), the open agent-to-agent protocol. It answers only from notes they chose to share, says which note, and waits for their approval on sensitive topics.

![The Doot chat app: two answers from a sample colleague, one of them stamped as approved by her](docs/images/chat.png)

## Try it

Open the [live demo](https://chat-theta-weld-37.vercel.app/), or run the same thing on your machine. It needs Node 22 or newer, and no keys or accounts. You also play the colleague who approves.

```
git clone https://github.com/garimatanejaa/doot
cd doot/chat
npm ci
npm run dev        # http://localhost:3000
```

## How it works

```mermaid
flowchart LR
    You["You"] --> Chat["Chat app<br/>TypeScript, AI SDK"]
    CC["Claude Code<br/>or a terminal"] --> CLI["doot ask, doot ask-mcp"]
    Chat -- "A2A + token" --> Doot
    CLI -- "A2A + token<br/>or signature" --> Doot
    subgraph Doot["Your colleague's Doot (Go)"]
        Gate["Policy: auto, ask, never"] --> Agent["Agent reads one<br/>topic's notes"]
        Agent --> Queue["Owner approves,<br/>edits or rejects"]
        Queue --> Out["Label, scrub secrets,<br/>write audit log"]
        Agent --> Out
    end
```

- **`cmd/`, `internal/`: the server (Go).** Each person runs one. For every topic they pick a mode: answer at once, ask me first, or never.
- **`chat/`: the chat app (Next.js, Vercel AI SDK).** It finds the right colleague and topic, asks several people at once, and shows each answer with its source, date and approval.
- **`doot cmux`:** your own agent asks from the terminal you already work in. See [below](#ask-from-your-own-agent-in-cmux).
- **`doot ask` and `doot ask-mcp`:** the same from any terminal, or from any agent that takes tool servers.

## Safe even when the model is fooled

Notes, questions and replies are all text someone else wrote, so any of them can try to steer a model. The limits are therefore in code, not in a prompt:

| If someone tries to | What stops it |
| --- | --- |
| Ask about a topic they were not given | The policy check says no before any model runs, and every refusal reads the same |
| Make the agent read other files | It gets a reader for one topic's folder, with `..`, absolute paths and escaping symlinks blocked |
| Fake an "approved by the owner" line | The server writes the label from facts and removes look-alikes from the answer |
| Get a secret that was pasted into a note | Known kinds of keys, passwords and card numbers are scrubbed from each note before the model reads it, and again from every answer. If scrubbing fails, nothing is sent |
| Use a reply to make *your* agent leak something | Once your agent has read a reply, every further question waits for your yes, and you see exactly what will be sent. The chat app and the Doot pane both work this way |
| Send your token somewhere else | It goes only to the colleague's own address, and redirects are refused |
| Rewrite history | The audit log is append-only, enforced by database triggers |

More in the [design document](docs/HLD.md).

## Run your own Doot

Needs Go 1.26 or newer and an Anthropic or Gemini key.

```
cp topics.example.yaml topics.yaml                     # what you share, and how
export ANTHROPIC_API_KEY=...                           # or Gemini, see the reference
export DOOT_OWNER_NAME="Your Name"
export DOOT_OWNER_TOKEN="$(openssl rand -base64 32)"   # password for your approval page
go run ./cmd/doot

go run ./cmd/doot caller add --name "Sam" --topics project-status   # prints Sam's token once
```

Questions arrive on port 8080. You approve answers at `http://127.0.0.1:8081` (user `owner`). To let colleagues reach it, put it on a [free Oracle Cloud server](docs/DEPLOY-ORACLE.md) with one command, or see [Docker and Tailscale](docs/DEPLOY.md) for any other machine.

## Ask from your own agent, in cmux

[cmux](https://cmux.com) is a Mac terminal made for running agents such as Claude Code. Doot adds a pane to its Dock:

<img src="docs/images/pane.png" width="420" alt="The Doot pane: a question waiting for your approval, a question your agent wants to send, and an approved answer">

```
go build -o ~/bin/doot ./cmd/doot      # any folder on your PATH
doot cmux                              # run it inside cmux
```

That makes your key, gives Claude Code the Doot tools and opens the pane. Then swap details with a colleague once:

1. Send them the public key that `doot cmux` printed. They run `doot caller add` with it, which prints a command for you.
2. You run that command, `doot colleague add sam --url https://sam-doot.example.com --caller c_...`.

Now tell your agent "ask Sam why they chose Postgres". It carries on working. The pane lights up when there is an answer, when a question needs your yes, and, with `doot cmux --owner http://127.0.0.1:8081`, when someone asks you. Your approval page opens beside the terminal.

To try it without a colleague or an AI key, run `bash scripts/try-cmux.sh` in cmux. You play both sides, with sample notes, and nothing of yours is changed.

Without cmux, `doot pane` shows the same thing in any Mac or Linux terminal. [More about the pane](docs/REFERENCE.md#cmux-and-the-doot-pane).

## Ask your own colleagues

This is for the chat app. Each colleague gives you an address and a token. Put them in `chat/.env.local`:

```
GEMINI_API_KEY=...            # or ANTHROPIC_API_KEY
DOOT_COLLEAGUES='[{"id":"sam","name":"Sam Rao","url":"https://sam-doot.example.com","tokenEnv":"DOOT_TOKEN_SAM"}]'
DOOT_TOKEN_SAM=...
DOOT_CHAT_PASSWORD=...        # 16 or more characters
```

Tokens stay on the server: the browser and the model never see them. [`chat/README.md`](chat/README.md) covers every setting and hosting it on Vercel.

## Tests

```
go vet ./... && go test ./... -race
cd chat && npm test
cd chat && npm run test:e2e    # starts the Go server and asks it questions through the chat app's client
```

One set of contract checks runs against both the real Go server and the demo's sample colleagues, so the two cannot drift apart. CI runs all of this on every pull request.

## Status

Built and tested with stand-in models, and with Gemini on sample notes. It has not been used with a real colleague's notes yet, and the cmux setup follows cmux's published commands but has not been run on a Mac yet. Waiting approvals are kept in memory, so restarting a Doot drops them.

## Docs

- [Reference](docs/REFERENCE.md): every command and setting, signed requests, stale notes, session capture.
- [Integration guide](docs/INTEGRATION.md): setting Doot up between two people and their agents.
- [How to write notes](docs/NOTES-GUIDE.md) the agent can answer from, with templates.
- Design: [high level](docs/HLD.md), [low level](docs/LLD.md), [rules and layout](docs/IMPLEMENTATION.md), [task list](docs/TASKS.md).
- Running it: [a free Oracle Cloud server](docs/DEPLOY-ORACLE.md), [Docker Compose and Tailscale](docs/DEPLOY.md), [Fly.io](docs/DEPLOY-FLY.md), [branch previews](docs/BRANCH-PREVIEW.md).
- [Changelog](CHANGELOG.md).
