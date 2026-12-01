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
- [x] 8b. Output redactor (`internal/redact`). Depends on: 8. Done when: tests prove that cloud keys, bearer tokens, private key blocks, JWTs and Luhn-valid card numbers are replaced by `[redacted:<rule>]` in every outgoing answer, including owner-approved and owner-edited text and artifact metadata, that lookalikes (order numbers, UUIDs, invalid card numbers) are left alone, and that a redactor error blocks the answer instead of sending it. Only rule names are written to the audit log, never the matched text. Runs on every path, so it also covers tasks 9 to 11 and the session cards below.
- [x] 9. Approval queue and page. Depends on: 7. Done when: an ask-me-first task appears; approve, edit and reject all work.
- [x] 10. Notification when approval is needed. Depends on: 9. Done when: a ping reaches the owner when a task is waiting.
- [x] 11. Audit log in SQLite. Depends on: 7. Done when: every request and reply is stored, and the owner can export it.
- [x] 12. Deploy to an always-on container. Depends on: 9, 11. Done when: the colleague's agent reaches it from their own machine. (Accepted 2026-12-02 with a mock colleague: a separate caller token and an A2A SDK client on the owner's laptop reached `https://doot-app.fly.dev` over the internet; card, 401, auto answer, and ask then owner edit-approve then collect all passed. Caveats: not a real colleague's machine, and the Fly account is a trial with no card, so the machine stops 5 minutes after each start and wakes on the next request, dropping waiting approvals. Approval pings go to an ntfy topic (`DOOT_NOTIFY_URL` secret) and were checked end to end.)
- [ ] 13. Real-question trial. Depends on: 12. Done when: you and your colleague each answer at least five real questions through it.

# Phase 2 tasks (planned on branch plan/redactor-and-session-cards; not started)

- [ ] 14. Asker-side client: `doot ask --to <url> --topic X "question"` plus an MCP tool that wraps it, so an agent can ask a colleague's Doot without hand-written A2A calls. Depends on: 8b, 12. Done when: against a running Doot it sends the question, polls `input-required` follow-ups until done, and prints the labeled answer.
- [ ] 15. Session capture (`internal/capture`, runs on the owner's laptop). Reads local Claude Code transcripts, skips trivial sessions, and only for projects on an opt-in allowlist. Depends on: 8b. Done when: a test transcript from an allowlisted project yields one summary input; a non-allowlisted project yields nothing; nothing is read or written outside the allowlist.
- [ ] 16. Session cards. Short markdown summary per session (goal, decisions, open items, files touched), redacted by `internal/redact` before it is written, saved to a `sessions` topic folder. Depends on: 15, 8b. Done when: a card containing a planted key, JWT and card number is written with all three redacted, and the card carries its date and project.
- [ ] 17. Owner review and publish. Cards sit in a review folder; only cards the owner approves move into the notes repo that Doot reads. Depends on: 16. Done when: an unapproved card is never visible to a caller.
- [ ] 18. Stale markers and superseded notes. A note or card can be marked superseded or past its review date; answers say so. Depends on: 8. Done when: an answer from a superseded note is labeled stale and names the newer note.
- [ ] 19. Signed requests (Ed25519 with nonce and timestamp) as an option beside bearer tokens. Depends on: 14. Done when: a replayed or stale-timestamp request is rejected and a bad signature is rejected.
