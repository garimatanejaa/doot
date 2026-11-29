# Doot

Ask my colleague's agent, not my colleague. Doot is a small Go service that answers questions from a shareable notes folder over the A2A protocol, with per-topic policy (auto-answer, ask me first, never) and an audit log.

Status: scaffold only. See `docs/TASKS.md` for what is built and what is next.

## Run
```
go run ./cmd/doot
```

## Docs
- `docs/IMPLEMENTATION.md`: rules, layout, request flow, work plan.
- `docs/TASKS.md`: Phase 1 task checklist.
- `topics.example.yaml`: copy to `topics.yaml` and edit to choose what is shareable.
