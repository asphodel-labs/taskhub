-- Added in version 16. The inbox also keeps the open pull requests of the user, which the page shows with those of the tasks.
-- The triggers for the revision go, because every table that a version changes gets them again.
DROP TRIGGER IF EXISTS revision_inbox_INSERT;
DROP TRIGGER IF EXISTS revision_inbox_UPDATE;
DROP TRIGGER IF EXISTS revision_inbox_DELETE;
ALTER TABLE inbox ADD COLUMN own INTEGER NOT NULL DEFAULT 0 CHECK (own IN (0, 1));
