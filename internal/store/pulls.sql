-- Added in version 2. The pull requests that the agents of tasks have created.
CREATE TABLE pulls (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES tasks (id),
    url        TEXT    NOT NULL UNIQUE,
    -- the rest is what GitHub said last, see PullStatus
    title      TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL DEFAULT '',
    draft      INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1)),
    mergeable  TEXT    NOT NULL DEFAULT '',
    review     TEXT    NOT NULL DEFAULT '',
    checks     TEXT    NOT NULL DEFAULT '',
    unresolved INTEGER NOT NULL DEFAULT 0,
    comments   INTEGER NOT NULL DEFAULT 0,
    closed_at  INTEGER,
    error      TEXT    NOT NULL DEFAULT '',             -- why the last check failed
    checked_at INTEGER
) STRICT;
