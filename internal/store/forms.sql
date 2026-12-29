-- Added in version 12. New work that the router has found in a message of the user. The user corrects it and submits it,
-- and only then there is a task.
CREATE TABLE forms (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id   INTEGER NOT NULL REFERENCES messages (id), -- of the user
    project_path TEXT    NOT NULL,
    title        TEXT    NOT NULL,
    description  TEXT    NOT NULL,
    brainstorm   INTEGER NOT NULL DEFAULT 0 CHECK (brainstorm IN (0, 1)),
    plan         INTEGER NOT NULL DEFAULT 0 CHECK (plan IN (0, 1)),
    peer_review  INTEGER NOT NULL DEFAULT 0 CHECK (peer_review IN (0, 1)),
    state        TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'submitted', 'discarded')),
    task_id      INTEGER REFERENCES tasks (id),             -- set when it is submitted
    created_at   INTEGER NOT NULL
) STRICT;
