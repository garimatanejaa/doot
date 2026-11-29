# Phase 1 tasks

Take the lowest-numbered task whose dependencies are done. Tick the box when its acceptance check passes as a test.

- [x] 1. Set up the repo and Go module. Depends on: none. Done when: the service starts and logs a line. (Scaffold in place; verify with `go run ./cmd/doot`.)
- [x] 2. MCP server over a notes folder, read-only. Depends on: 1. Done when: a test client can list and read notes, and cannot read outside the folder.
- [x] 3. Topic config file: topic, folders, answer mode. Depends on: 1. Done when: topics load from a file, and bad config fails at startup.
- [x] 4. A2A server with an agent card. Depends on: 1. Done when: the a2a CLI resolves the agent card.
- [x] 5. Bearer-token auth for callers. Depends on: 4. Done when: unknown callers see the card but no skills; known callers can send a task.
- [x] 6. Agent answers one question from the notes, with sources. Depends on: 2, 4. Done when: a question returns an answer naming the source file and its date.
- [x] 5b. SQLite store with embedded migrations for callers and caller_topics only (requests and audit stay in task 11), plus a CLI: `doot caller add --name X --topics a,b` (32-byte random token printed once, only its SHA-256 hash stored), `doot caller list`, `doot caller revoke <id>`; replaces the noCallers lookup. Depends on: 5. Done when: add, list and revoke work, a revoked caller is rejected, and the token is never stored or logged in plain text. Also: request body size limit, max question length and server timeouts on /invoke.
- [x] 7. Policy gate: auto-answer, ask me first, never. Depends on: 3, 5, 5b, 6. Done when: each mode behaves as documented; never returns rejected.
- [x] 8. Answer labeling. Depends on: 6. Done when: every answer says it is from the owner's agent, with source, date and unverified.
- [x] 9. Approval queue and page. Depends on: 7. Done when: an ask-me-first task appears; approve, edit and reject all work.
- [x] 10. Notification when approval is needed. Depends on: 9. Done when: a ping reaches the owner when a task is waiting.
- [x] 11. Audit log in SQLite. Depends on: 7. Done when: every request and reply is stored, and the owner can export it.
- [ ] 12. Deploy to an always-on container. Depends on: 9, 11. Done when: the colleague's agent reaches it from their own machine.
- [ ] 13. Real-question trial. Depends on: 12. Done when: you and your colleague each answer at least five real questions through it.
