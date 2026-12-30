-- Added in version 22. Whether a pull request of a task is in the merge queue. The inbox knows it since version 13.
ALTER TABLE pulls ADD COLUMN queued INTEGER NOT NULL DEFAULT 0 CHECK (queued IN (0, 1));
