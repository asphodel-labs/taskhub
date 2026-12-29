-- Added in version 6. The items on GitHub that wait for the user, as the last check found them.
CREATE TABLE inbox (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,      -- never used again: a click must not count for a later item
    url          TEXT    NOT NULL UNIQUE,
    kind         TEXT    NOT NULL CHECK (kind IN ('pull', 'issue', 'discussion')),
    reason       TEXT    NOT NULL CHECK (reason IN ('review', 'assigned', 'mentioned')),
    title        TEXT    NOT NULL,
    author       TEXT    NOT NULL,
    project_path TEXT    NOT NULL,
    updated_at   INTEGER NOT NULL,                       -- on GitHub
    hidden       INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)), -- until updated_at changes
    task_id      INTEGER REFERENCES tasks (id)           -- that the user started for it
) STRICT;
