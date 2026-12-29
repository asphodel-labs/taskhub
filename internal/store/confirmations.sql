-- Added in version 17. When the user confirmed the result of a task. A task that was confirmed before has no row.
CREATE TABLE confirmations (
    task_id      INTEGER PRIMARY KEY REFERENCES tasks (id),
    confirmed_at INTEGER NOT NULL
) STRICT;
