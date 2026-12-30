-- Added in version 23. Whether the pull request of a review was closed without a merge when the agent last heard of it.
ALTER TABLE follows ADD COLUMN closed INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1));
ALTER TABLE follows ADD COLUMN old_closed INTEGER NOT NULL DEFAULT 0; -- as old_head
