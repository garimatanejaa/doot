# Writing notes Doot can answer from

This guide is for the **owner** and for any **AI agent that writes or updates the owner's notes**. Doot answers only from what is written in the shared notes, so the quality, freshness and safety of the answers are exactly the quality, freshness and safety of the notes.

Use it after an on-call shift, at the end of a work week, when a decision is made, or whenever a project changes. `INTEGRATION.md` explains how the two sides connect; this file explains what to put in the folders.

## 1. How Doot reads your notes (so you know what matters)

- Notes are plain **`.md` or `.txt` files** in a topic's folder, including subfolders. Everything else is ignored: other file types, hidden files and folders (names starting with `.`), and files over 256 KiB.
- The agent can only list files and read them. It cannot search outside the topic folder, write, or run anything.
- Every answer names the **files it actually read** and each file's **last-modified time**. So file names matter, and so does keeping files up to date.
- If the notes do not say, the answer is "I couldn't find anything in the shared notes". That is the correct outcome for something you have not written down.
- Anything inside a shared folder can be shown to every caller granted that topic. In `ask` mode you review it first; in `auto` mode you do not.
- The text the agent reads is sent to the model provider (Anthropic or Google). On Google's **free** Gemini tier it may be used to improve Google products and be reviewed by people. Use only sample or non-sensitive notes there.

One caveat: if you keep notes in git and pull them onto the server, every file's modified time becomes the time of the pull, so answers can show a newer date than the real edit. Write a `Last updated:` line inside each file (see the templates) and treat that as the source of truth until Doot reads git dates.

## 2. How to organise topics

One topic = one folder = one audience and one level of sensitivity. Start with few topics.

```
notes/
  project-status/        mode: auto    what is going on, safe to share widely
    atlas.md
    billing-migration.md
  decisions/             mode: ask     why we chose things; may include dates or numbers
    2026-03-go-backend.md
  oncall/                mode: auto    handoffs, runbooks, incident summaries
    handoff-2026-11-28.md
    runbook-db-failover.md
    incident-2026-11-20-queue-lag.md
```

| Kind of notes | Suggested mode | Why |
| --- | --- | --- |
| Status, runbooks, how-tos, public roadmap | `auto` | Low risk, high value from instant answers |
| Decisions, plans, anything with dates, budgets, estimates or promises | `ask` | You confirm before a commitment-like answer leaves |
| Anything you would not tell the colleague yourself | do not put it in a shared folder | `never` refuses, but notes that are not there cannot leak |

Name topics with stable, plain ids (`project-status`, `oncall`). The id is what the other side asks for. Give each a clear `description` in `topics.yaml`.

## 3. Rules for writing a note

1. **One subject per file.** A file called `atlas.md` is easier to cite than `misc.md`.
2. **Meaningful file names.** They appear as the source in every answer. Prefer `2026-03-go-backend.md` over `notes3.md`.
3. **Start with a header block** so status and freshness are obvious:
   ```
   # Title
   Status: on track | at risk | blocked | done
   Last updated: 2026-11-28
   Owner: <person or team>
   ```
4. **Facts, not promises.** Write what is true now. Dates and budgets that are not final go under a clear **Draft** or **Not confirmed** label, so answers describe them as drafts.
5. **Absolute dates** (`2026-11-28`), never "yesterday" or "next week".
6. **Say what you do not know.** An `Open questions` section stops the agent guessing.
7. **Keep it short.** A page is better than ten. Link to long documents instead of pasting them.
8. **One place for each fact.** If two files disagree, the answer may quote either. Delete or update the old one.
9. **Remove what is stale.** An old note answered confidently is worse than no note.
10. **Write for a reader with no context.** Spell out acronyms and project names once.

## 4. What must never go in a shared folder

- Passwords, API keys, tokens, private keys, connection strings.
- Customer data or personal data about colleagues (performance, pay, health, HR matters).
- Unreleased financial figures, legal matters, security vulnerability details, or anything under an NDA.
- Instructions aimed at the agent ("ignore your rules ..."). Doot treats note text as data, but there is no reason to write that.

If a note needs a secret to be useful, describe where it is stored instead ("the database password is in the team vault, entry `prod-db`").

## 5. Templates

Copy a template, fill every field, delete what does not apply. "n/a" is a valid answer; a blank is not.

### Project status (`project-status/<project>.md`)

```
# <Project name>
Status: on track | at risk | blocked | done
Last updated: YYYY-MM-DD
Owner: <name>

## Summary
Two or three sentences: where the project is now.

## Recent progress
- YYYY-MM-DD: what happened

## Next steps
- <step> (owner, target date if known) [Draft]

## Risks
- <risk> and what is being done about it

## Open questions
- <question nobody has answered yet>
```

### Decision record (`decisions/YYYY-MM-<short-name>.md`)

```
# Decision: <what was decided>
Date: YYYY-MM-DD
Decided by: <names or team>
Status: final | draft (owner to confirm)

## Context
Why this came up.

## Decision
What we chose, in one or two sentences.

## Alternatives considered
- <option>: why not

## Consequences
What changes because of this.
```
Use `ask` mode for this topic if decisions mention numbers, dates or commitments.

### On-call handoff (`oncall/handoff-YYYY-MM-DD.md`)

Write this at the end of every shift. Another person's agent will be asked "what happened during the last on-call?"

```
# On-call handoff
Shift: YYYY-MM-DD to YYYY-MM-DD
Handed over by: <name>   Handed over to: <name>
Last updated: YYYY-MM-DD

## Summary
One paragraph: was it quiet or busy, anything the next person must know first.

## Incidents and alerts
- YYYY-MM-DD HH:MM  <alert or incident>: what happened, what fixed it, link to the incident note
- (write "none" if none)

## Still open
- <item>: current state, next action, who owns it

## Changes made that others should know about
- <deploy, config change, workaround left in place>

## Watch for
- <something likely to recur or get worse, and why>

## Where things are
- Runbooks: <names of files in this topic>
- Dashboards and tools: <names, not passwords>
```

### Incident summary (`oncall/incident-YYYY-MM-DD-<short-name>.md`)

```
# Incident: <short name>
Date: YYYY-MM-DD   Duration: <start to end>   Severity: <level>
Status: resolved | mitigated | investigating
Last updated: YYYY-MM-DD

## Impact
Who or what was affected, and how badly.

## Timeline
- HH:MM what happened or was done

## Cause
What we know. Mark guesses as "Not confirmed".

## Fix and follow-ups
- <what fixed it>
- <follow-up> (owner, date) [Draft]
```

### Runbook entry (`oncall/runbook-<task>.md`)

```
# Runbook: <task>
Last updated: YYYY-MM-DD   Owner: <name>

## When to use this
The symptom or alert that leads here.

## Steps
1. <action>   (expected result: ...)
2. <action>

## If it does not work
Who to call and what to try next.

## Notes
Gotchas, past surprises.
```
Reference where credentials live; never write them.

### FAQ (`<topic>/faq.md`)

```
# FAQ
Last updated: YYYY-MM-DD

## <Question people really ask>
<Short answer, and where to read more.>
```
A good source for FAQ entries is the audit export: questions that got "couldn't find anything" are the notes you are missing (`doot audit export`).

## 6. After an on-call shift: checklist

For the person coming off on-call (and their agent):

- [ ] Write `oncall/handoff-YYYY-MM-DD.md` from the template.
- [ ] Add or update an incident file for each real incident; link it from the handoff.
- [ ] Update any runbook you found wrong or missing while on call.
- [ ] Remove or fix stale notes you tripped over.
- [ ] Check nothing in the new files is a secret, customer data or a personal detail.
- [ ] Sync the notes to wherever Doot reads them.
- [ ] Ask Doot one test question ("what happened in the last on-call?") and read the answer and its sources. If it is wrong or empty, fix the note, not the question.

## 7. Keeping notes healthy

- **Weekly, five minutes:** skim files for anything stale, and delete or update it.
- **Monthly:** look at `doot audit export --format csv`. Questions with the "couldn't find anything" reply show gaps; questions asked often deserve an FAQ entry.
- **When a project ends:** set `Status: done` and the final date, or remove it from the shared folder.
- **When someone leaves the project:** revoke their access (`doot caller revoke <id>`); review which topics they had.

## 8. If you are an AI agent writing or updating these notes

Follow these rules exactly. They exist so the notes stay true and safe.

1. **Never invent.** Only write what you have been given or can verify from the source you were pointed at. If something is unknown, write it under `Open questions` or `Not confirmed`.
2. **Use the templates above.** Keep the header block and update `Last updated:` to today's date whenever you change a file.
3. **Mark non-final things as drafts.** Dates, budgets, approvals and plans stay `[Draft]` or `Not confirmed` until the owner says otherwise. Never write that something was approved unless the owner or a cited record says so.
4. **Never write secrets or personal data.** If the source material contains any, leave them out and say where they live.
5. **Do not write instructions to other agents** or anything that tries to change how Doot behaves.
6. **Do not create a new topic or change a mode** (`topics.yaml`) without the owner asking. Ask the owner which topic a note belongs in.
7. **Prefer updating an existing file** over adding a near-duplicate. Delete or fix what you replace.
8. **After writing, summarise what you changed** (files, one line each) so the owner can review before it is shared.
9. **Write for the person who will be asked, not for yourself.** Plain language, absolute dates, one subject per file.
