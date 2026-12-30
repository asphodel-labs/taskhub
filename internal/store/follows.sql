-- Added in version 21. The pull requests whose changes on GitHub the hub tells to the agent of a task: those that the task
-- has created, and the one that it reviews.
CREATE TABLE follows (
    task_id    INTEGER NOT NULL REFERENCES tasks (id),
    url        TEXT    NOT NULL,
    review     INTEGER NOT NULL CHECK (review IN (0, 1)),
    -- the next three are what the agent knows, see PullActivity
    head       TEXT    NOT NULL DEFAULT '',             -- the last commit, empty before the first check
    seen_at    INTEGER NOT NULL DEFAULT 0,              -- when the last comment or review was written, or when the task created the pull request
    checks     TEXT    NOT NULL DEFAULT '' CHECK (checks IN ('', 'passed', 'failed')), -- the last result
    note_id    INTEGER REFERENCES messages (id),        -- the last note to the agent
    -- what the agent knew before that note, for a note that is dropped before the agent gets it
    old_head    TEXT    NOT NULL DEFAULT '',
    old_seen_at INTEGER NOT NULL DEFAULT 0,
    old_checks  TEXT    NOT NULL DEFAULT '',
    merged     INTEGER NOT NULL DEFAULT 0 CHECK (merged IN (0, 1)), -- nothing is left to follow
    checked_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (task_id, url)
) STRICT;
ALTER TABLE tasks ADD COLUMN follow INTEGER NOT NULL DEFAULT 1 CHECK (follow IN (0, 1)); -- the switch of the user
INSERT INTO follows (task_id, url, review) SELECT task_id, url, 0 FROM pulls WHERE state IN ('', 'OPEN');
-- the reason of an item can have changed since its task was started, so the task says whether it is a review
INSERT INTO follows (task_id, url, review) SELECT task_id, url, 1 FROM inbox JOIN tasks ON tasks.id = task_id
    WHERE kind = 'pull' AND is_review = 1 ON CONFLICT DO NOTHING;
CREATE TRIGGER follow_created AFTER INSERT ON pulls
    BEGIN INSERT INTO follows (task_id, url, review, seen_at) VALUES (NEW.task_id, NEW.url, 0, CAST(unixepoch('subsec') * 1000 AS INTEGER)) ON CONFLICT DO NOTHING; END;
CREATE TRIGGER follow_review AFTER UPDATE OF task_id ON inbox
    WHEN OLD.task_id IS NULL AND NEW.task_id IS NOT NULL AND NEW.kind = 'pull' AND NEW.reason IN ('review', 'open')
    BEGIN INSERT INTO follows (task_id, url, review) VALUES (NEW.task_id, NEW.url, 1) ON CONFLICT DO NOTHING; END;
