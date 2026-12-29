-- Added in version 9. The branch with the work of a task, as its agent named it with the result.
CREATE TABLE branches (
    task_id     INTEGER PRIMARY KEY REFERENCES tasks (id),
    name        TEXT    NOT NULL,
    last_commit TEXT    NOT NULL,
    place       TEXT    NOT NULL CHECK (place IN ('unmerged', 'merged', 'done')), -- see git.Place
    missing     INTEGER NOT NULL,                       -- commits that the main branch lacks
    saved_at    INTEGER NOT NULL                        -- when the agent named it
) STRICT;
