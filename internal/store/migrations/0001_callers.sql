-- Callers are the colleagues (or their agents) allowed to send tasks.
-- Only the SHA-256 hash of a token is stored, never the token (hard rule 6).
CREATE TABLE callers (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL CHECK (length(trim(name)) > 0),
    token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
    created_at TEXT NOT NULL,
    revoked_at TEXT
);

-- Topics each caller may ask about. Policy (task 7) reads this.
CREATE TABLE caller_topics (
    caller_id TEXT NOT NULL REFERENCES callers(id) ON DELETE CASCADE,
    topic     TEXT NOT NULL CHECK (length(topic) > 0),
    PRIMARY KEY (caller_id, topic)
);
