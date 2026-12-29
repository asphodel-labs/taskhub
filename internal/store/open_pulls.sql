-- Added in version 11. The inbox also has open pull requests that do not wait for the user, and says which ones are drafts.
-- SQLite cannot change a CHECK, so the table is made again.
CREATE TABLE inbox_new (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,      -- never used again: a click must not count for a later item
    url          TEXT    NOT NULL UNIQUE,
    kind         TEXT    NOT NULL CHECK (kind IN ('pull', 'issue', 'discussion')),
    reason       TEXT    NOT NULL CHECK (reason IN ('review', 'assigned', 'mentioned', 'open')), -- open: it does not wait
    title        TEXT    NOT NULL,
    author       TEXT    NOT NULL,
    project_path TEXT    NOT NULL,
    updated_at   INTEGER NOT NULL,                       -- on GitHub
    hidden       INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)), -- until updated_at changes
    task_id      INTEGER REFERENCES tasks (id),          -- that the user started for it
    labels       TEXT    NOT NULL DEFAULT '[]',          -- JSON list of names
    bot          INTEGER NOT NULL DEFAULT 0 CHECK (bot IN (0, 1)), -- the author is a bot
    draft        INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1))
) STRICT;
INSERT INTO inbox_new (id, url, kind, reason, title, author, project_path, updated_at, hidden, task_id, labels, bot)
    SELECT id, url, kind, reason, title, author, project_path, updated_at, hidden, task_id, labels, bot FROM inbox;
DELETE FROM sqlite_sequence WHERE name = 'inbox_new';
INSERT INTO sqlite_sequence (name, seq) SELECT 'inbox_new', seq FROM sqlite_sequence WHERE name = 'inbox';
DROP TABLE inbox;
ALTER TABLE inbox_new RENAME TO inbox;
