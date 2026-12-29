-- Added in version 14. The worktrees that the agents of tasks have made or used.
CREATE TABLE worktrees (
    path         TEXT    NOT NULL,
    task_id      INTEGER NOT NULL REFERENCES tasks (id),
    first_commit TEXT    NOT NULL,                      -- this and the next one as in git.Origin
    made_at      INTEGER NOT NULL,                      -- Unix seconds
    kept         TEXT    NOT NULL DEFAULT '',           -- why the hub did not remove it when the task was done
    PRIMARY KEY (path, task_id)
) STRICT;
-- the last commit of a pull request into the default branch, to find out which work was merged
ALTER TABLE pulls ADD COLUMN last_commit TEXT NOT NULL DEFAULT '';
