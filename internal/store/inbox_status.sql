-- Added in version 13. How each pull request of the inbox is on GitHub, see InboxItem. Empty before the next check.
-- The triggers for the revision go, because every table that a version changes gets them again.
DROP TRIGGER IF EXISTS revision_inbox_INSERT;
DROP TRIGGER IF EXISTS revision_inbox_UPDATE;
DROP TRIGGER IF EXISTS revision_inbox_DELETE;
ALTER TABLE inbox ADD COLUMN mergeable TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox ADD COLUMN review TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox ADD COLUMN checks TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox ADD COLUMN queued INTEGER NOT NULL DEFAULT 0 CHECK (queued IN (0, 1)); -- in the merge queue
