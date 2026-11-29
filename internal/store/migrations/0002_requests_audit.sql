-- One row per question asked, and an append-only trail of what happened to it.
-- Times are fixed-width UTC strings, so they sort correctly as text.
CREATE TABLE requests (
    id            TEXT PRIMARY KEY,
    caller_id     TEXT NOT NULL REFERENCES callers(id),
    topic         TEXT NOT NULL,
    question      TEXT NOT NULL,
    state         TEXT NOT NULL CHECK (state IN ('submitted','working','input-required','completed','rejected','failed')),
    mode          TEXT NOT NULL DEFAULT '',
    draft_text    TEXT NOT NULL DEFAULT '',
    draft_sources TEXT NOT NULL DEFAULT '[]',
    final_text    TEXT NOT NULL DEFAULT '',
    verdict       TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    decided_at    TEXT
);
CREATE INDEX requests_created ON requests (created_at);

-- request_id deliberately has no foreign key: the trail must outlive the request row.
CREATE TABLE audit (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id TEXT NOT NULL,
    at         TEXT NOT NULL,
    event      TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_request ON audit (request_id, id);

-- Append-only, enforced by the database itself.
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit
BEGIN
    SELECT RAISE(ABORT, 'audit rows are append-only');
END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit
BEGIN
    SELECT RAISE(ABORT, 'audit rows are append-only');
END;
